package bridge

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

func TunnelFile(c Config) (string, string, error) {
	if c.PublicURL == "" {
		return "", "", errors.New("请先填写公网 HTTPS 地址")
	}
	u, e := url.Parse(c.PublicURL)
	if e != nil {
		return "", "", e
	}
	switch c.Tunnel.Provider {
	case "ngrok":
		if c.Tunnel.NgrokToken == "" {
			return "", "", errors.New("请填写 ngrok Authtoken")
		}
		return "ngrok.yml", fmt.Sprintf("version: 3\nagent:\n  authtoken: %s\n  web_addr: false\n  remote_management: false\nendpoints:\n  - name: webgemini\n    url: %s\n    upstream:\n      url: %s\n", strconv.Quote(c.Tunnel.NgrokToken), strconv.Quote(c.PublicURL), strconv.Quote("http://"+c.Listen)), nil
	case "frp":
		if c.Tunnel.Server == "" || c.Tunnel.Cert == "" || c.Tunnel.Key == "" {
			return "", "", errors.New("frp 需要服务器地址和 HTTPS 证书、私钥路径")
		}
		if u.Port() != "" && u.Port() != "443" {
			return "", "", errors.New("frp 模板需要公网 HTTPS 使用 443 端口")
		}
		return "frpc.toml", fmt.Sprintf("serverAddr = %s\nserverPort = %d\n\n[auth]\nmethod = \"token\"\ntoken = %s\n\n[transport.tls]\nenable = true\n\n[[proxies]]\nname = \"webgemini\"\ntype = \"https\"\ncustomDomains = [%s]\n\n[proxies.plugin]\ntype = \"https2http\"\nlocalAddr = %s\ncrtPath = %s\nkeyPath = %s\n", strconv.Quote(c.Tunnel.Server), c.Tunnel.Port, strconv.Quote(c.Tunnel.FRPToken), strconv.Quote(u.Hostname()), strconv.Quote(c.Listen), strconv.Quote(c.Tunnel.Cert), strconv.Quote(c.Tunnel.Key)), nil
	}
	return "", "", errors.New("不支持该隧道")
}

type TunnelStatus struct {
	Running  bool       `json:"running"`
	Provider string     `json:"provider"`
	Started  *time.Time `json:"started,omitempty"`
	Log      string     `json:"log"`
}
type Tunnel struct {
	mu     sync.Mutex
	cmd    *exec.Cmd
	cancel context.CancelFunc
	status TunnelStatus
	output *cappedOutput
	done   chan struct{}
}

func (t *Tunnel) Start(parent context.Context, s *Store) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cmd != nil {
		return errors.New("隧道已启动，请先停止")
	}
	c := s.Config()
	name, data, err := TunnelFile(c)
	if err != nil {
		return err
	}
	exe := c.Tunnel.Executable
	if exe == "" {
		return errors.New("请填写隧道程序路径")
	}
	if !filepath.IsAbs(exe) {
		exe, err = exec.LookPath(exe)
		if err != nil {
			return err
		}
	}
	base := strings.ToLower(strings.TrimSuffix(filepath.Base(exe), ".exe"))
	want := "ngrok"
	if c.Tunnel.Provider == "frp" {
		want = "frpc"
	}
	if base != want {
		return fmt.Errorf("所选程序需要为 %s", want)
	}
	path := filepath.Join(s.Dir, name)
	if err = os.WriteFile(path, []byte(data), 0600); err != nil {
		return err
	}
	args := []string{"start", "--all", "--config", path}
	if c.Tunnel.Provider == "frp" {
		args = []string{"-c", path}
	}
	return t.startLocked(parent, exe, args, c.Tunnel.Provider)
}

// The caller holds mu. Both manual and automatic tunnels share process cleanup
// and status so the admin page can stop a tunnel started by the launcher.
func (t *Tunnel) startLocked(parent context.Context, exe string, args []string, provider string) error {
	if t.cmd != nil {
		return errors.New("隧道已启动，请先停止")
	}
	ctx, cancel := context.WithCancel(parent)
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.WaitDelay = 2 * time.Second
	out := &cappedOutput{}
	cmd.Stdout = out
	cmd.Stderr = out
	cleanup, err := startProcess(cmd)
	if err != nil {
		cancel()
		return err
	}
	now := time.Now()
	t.cmd = cmd
	t.cancel = cancel
	t.output = out
	t.done = make(chan struct{})
	done := t.done
	t.status = TunnelStatus{Running: true, Provider: provider, Started: &now}
	go func() {
		err := cmd.Wait()
		cleanup()
		cancel()
		t.mu.Lock()
		defer t.mu.Unlock()
		t.status.Running = false
		t.status.Log = out.String()
		if err != nil {
			t.status.Log += "\n" + err.Error()
		}
		t.cmd = nil
		t.cancel = nil
		close(done)
	}()
	return nil
}
func (t *Tunnel) Stop() {
	t.mu.Lock()
	cancel, done := t.cancel, t.done
	t.mu.Unlock()
	if cancel != nil {
		cancel()
		if done != nil {
			select {
			case <-done:
			case <-time.After(5 * time.Second):
			}
		}
	}
}
func (t *Tunnel) Status(s *Store) TunnelStatus {
	t.mu.Lock()
	defer t.mu.Unlock()
	v := t.status
	if t.cmd != nil && t.output != nil {
		v.Log = t.output.String()
	}
	cfg := s.Config()
	sec := s.Secrets()
	for _, key := range []string{cfg.Tunnel.NgrokToken, cfg.Tunnel.FRPToken, sec.Admin, sec.Bearer, sec.Owner, sec.ClientSecret} {
		if key != "" {
			v.Log = strings.ReplaceAll(v.Log, key, "[已隐藏]")
		}
	}
	return v
}
func localhostHost(host string) bool {
	h, _, err := net.SplitHostPort(host)
	if err != nil {
		h = host
	}
	ip := net.ParseIP(strings.Trim(h, "[]"))
	return ip != nil && ip.IsLoopback()
}
