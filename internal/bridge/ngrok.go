package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// StartNgrok obtains the actual endpoint before the application's listeners
// serve requests. A failed launch leaves the old public URL intact.
func (t *Tunnel) StartNgrok(ctx context.Context, s *Store, progress io.Writer) error {
	c := s.Config()
	if token := strings.TrimSpace(os.Getenv("NGROK_AUTHTOKEN")); token != "" {
		c.Tunnel.NgrokToken = token
	}
	if c.Tunnel.NgrokToken == "" {
		return errors.New("请运行 start.cmd 输入 ngrok Authtoken，或设置 NGROK_AUTHTOKEN 环境变量")
	}
	exe, err := ensureNgrok(ctx, s, progress)
	if err != nil {
		return err
	}
	// Each launch gets its own loopback API rather than attaching to an
	// unrelated ngrok instance on the usual port 4040.
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	apiAddr := listener.Addr().String()
	_ = listener.Close()
	path := filepath.Join(s.Dir, "ngrok-auto.yml")
	data := fmt.Sprintf("version: 3\nagent:\n  authtoken: %s\n  web_addr: %s\n  remote_management: false\n", strconv.Quote(c.Tunnel.NgrokToken), strconv.Quote(apiAddr))
	if err = os.WriteFile(path, []byte(data), 0600); err != nil {
		return err
	}
	args := []string{"http", "http://" + c.Listen, "--config", path, "--inspect=false", "--log", "stdout", "--log-format", "json"}
	if c.Tunnel.Provider == "ngrok" && c.PublicURL != "" {
		args = append(args, "--url", c.PublicURL)
	}
	c.Tunnel.Provider, c.Tunnel.Executable = "ngrok", exe
	// Persist the token before launching so even failure logs can be redacted.
	if err = s.Update(c); err != nil {
		return err
	}
	fmt.Fprintln(progress, "Starting ngrok / 正在启动 ngrok 并获取公网地址……")
	t.mu.Lock()
	err = t.startLocked(ctx, exe, args, "ngrok")
	done := t.done
	t.mu.Unlock()
	if err != nil {
		return err
	}
	succeeded := false
	defer func() {
		if !succeeded {
			t.Stop()
		}
	}()
	readyCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	client := &http.Client{Timeout: time.Second, Transport: &http.Transport{Proxy: nil}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-readyCtx.Done():
			return fmt.Errorf("等待 ngrok 公网地址失败，请检查网络和 Authtoken: %w", readyCtx.Err())
		case <-done:
			return fmt.Errorf("ngrok 启动失败，请检查 Authtoken、账号和域名配置:\n%s", t.Status(s).Log)
		case <-tick.C:
			publicURL, err := ngrokEndpoint(readyCtx, client, "http://"+apiAddr, c.Listen)
			if err != nil || publicURL == "" {
				continue
			}
			c.PublicURL = publicURL
			if err = s.Update(c); err != nil {
				return fmt.Errorf("保存公网地址失败: %w", err)
			}
			fmt.Fprintf(progress, "Public URL saved / 公网地址已保存: %s\nMCP: %s/mcp\n", publicURL, publicURL)
			succeeded = true
			return nil
		}
	}
}

func ngrokEndpoint(ctx context.Context, client *http.Client, base, listen string) (string, error) {
	// New agents expose endpoints. Older v3 agents use the tunnels response.
	for _, path := range []string{"/api/endpoints", "/api/tunnels"} {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
		if err != nil {
			return "", err
		}
		resp, err := client.Do(req)
		if err != nil {
			return "", err
		}
		var result struct {
			Endpoints []struct {
				URL      string `json:"url"`
				Upstream struct {
					URL string `json:"url"`
				} `json:"upstream"`
			} `json:"endpoints"`
			Tunnels []struct {
				URL    string `json:"public_url"`
				Config struct {
					Addr string `json:"addr"`
				} `json:"config"`
			} `json:"tunnels"`
		}
		if resp.StatusCode == http.StatusOK {
			err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&result)
		}
		_ = resp.Body.Close()
		if err != nil {
			return "", err
		}
		accept := func(raw, upstream string) string {
			if strings.TrimSuffix(strings.TrimPrefix(upstream, "http://"), "/") != listen {
				return ""
			}
			u, e := url.Parse(raw)
			if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
				return ""
			}
			return strings.TrimSuffix(raw, "/")
		}
		for _, endpoint := range result.Endpoints {
			if value := accept(endpoint.URL, endpoint.Upstream.URL); value != "" {
				return value, nil
			}
		}
		for _, tunnel := range result.Tunnels {
			if value := accept(tunnel.URL, tunnel.Config.Addr); value != "" {
				return value, nil
			}
		}
	}
	return "", nil
}
