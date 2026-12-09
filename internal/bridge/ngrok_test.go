package bridge

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Re-exec the test binary as a synthetic ngrok. No real credentials or public
// tunnel are needed to exercise startup, persistence and process cleanup.
func TestMain(m *testing.M) {
	if marker := os.Getenv("WEBGEMINI_TEST_LAUNCHER"); marker != "" {
		if len(os.Args) != 4 || os.Args[1] != "-data" || os.Args[3] != "-ngrok" || os.Getenv("NGROK_AUTHTOKEN") != "synthetic-script-token" {
			os.Exit(6)
		}
		if os.WriteFile(marker, []byte("started"), 0600) != nil {
			os.Exit(7)
		}
		return
	}
	if mode := os.Getenv("WEBGEMINI_TEST_NGROK"); mode != "" {
		fakeNgrok(mode)
		return
	}
	os.Exit(m.Run())
}

func fakeNgrok(mode string) {
	var config string
	for i, arg := range os.Args {
		if arg == "--config" && i+1 < len(os.Args) {
			config = os.Args[i+1]
		}
	}
	data, err := os.ReadFile(config)
	if err != nil {
		os.Exit(3)
	}
	fields := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), ": ")
		if ok {
			fields[key], _ = strconv.Unquote(value)
		}
	}
	if mode == "failure" {
		fmt.Println("invalid authtoken " + fields["authtoken"])
		os.Exit(1)
	}
	if mode == "hang" {
		for {
			time.Sleep(time.Second)
		}
	}
	if len(os.Args) < 3 || os.Args[1] != "http" || !strings.Contains(strings.Join(os.Args, " "), "--inspect=false") {
		os.Exit(4)
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/endpoints" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"endpoints": []any{map[string]any{"url": "https://launcher.example.com", "upstream": map[string]string{"url": os.Args[2]}}}})
	})
	if http.ListenAndServe(fields["web_addr"], handler) != nil {
		os.Exit(5)
	}
}

func launcherFixture(t *testing.T, mode string) *App {
	t.Helper()
	t.Setenv("NGROK_AUTHTOKEN", "")
	t.Setenv("WEBGEMINI_TEST_NGROK", mode)
	dir := t.TempDir()
	name := "ngrok"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path := filepath.Join(t.TempDir(), name)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, data, 0700); err != nil {
		t.Fatal(err)
	}
	c := DefaultConfig()
	freeAddr := func() string {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		return l.Addr().String()
	}
	c.Listen, c.AdminListen = freeAddr(), freeAddr()
	c.PublicURL = "https://previous.example.com"
	c.Tunnel.Executable, c.Tunnel.NgrokToken = path, "synthetic-ngrok-token"
	c.Workspaces = []Workspace{{Name: "synthetic", Path: t.TempDir(), Read: true, Write: true, Bash: BashApprove}}
	if err = saveJSON(filepath.Join(dir, "config.json"), c); err != nil {
		t.Fatal(err)
	}
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	return NewApp(s)
}

func TestLauncherStartsAppAfterSavingURLAndStopsOwnedTunnel(t *testing.T) {
	a := launcherFixture(t, "success")
	old := a.Store.Config()
	secrets := a.Store.Secrets()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- a.RunWithNgrok(ctx, io.Discard) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(8 * time.Second):
			t.Error("app did not stop")
		}
	})
	client := &http.Client{Timeout: 200 * time.Millisecond}
	deadline := time.Now().Add(8 * time.Second)
	for {
		resp, err := client.Get("http://" + old.Listen + "/healthz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("app never became ready")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if a.Store.Config().PublicURL != "https://launcher.example.com" {
		t.Fatal("app started before saving URL")
	}
	reopened, err := OpenStore(a.Store.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Config().PublicURL != "https://launcher.example.com" || reopened.Config().Workspaces[0] != old.Workspaces[0] {
		t.Fatal("URL or existing workspace did not persist")
	}
	if a.Store.Secrets().Admin != secrets.Admin || a.Store.Secrets().Bearer != secrets.Bearer {
		t.Fatal("credentials changed")
	}
	if !a.Tunnel.Status(a.Store).Running {
		t.Fatal("managed tunnel is not running")
	}
	// An occupied app port is rejected before touching ngrok or configuration.
	duplicate, err := OpenStore(a.Store.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = NewApp(duplicate).RunWithNgrok(ctx, io.Discard); err == nil {
		t.Fatal("duplicate startup succeeded")
	}
	if !a.Tunnel.Status(a.Store).Running {
		t.Fatal("duplicate startup stopped original tunnel")
	}
	req, _ := http.NewRequest(http.MethodPost, "http://"+old.AdminListen+"/api/tunnel/stop", nil)
	req.Header.Set("Authorization", "Bearer "+secrets.Admin)
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 || a.Tunnel.Status(a.Store).Running {
		t.Fatal("admin stop did not stop automatic tunnel")
	}
}

func TestLauncherFailurePreservesURLAndRedactsToken(t *testing.T) {
	a := launcherFixture(t, "failure")
	old := a.Store.Config()
	var output bytes.Buffer
	err := a.RunWithNgrok(context.Background(), &output)
	if err == nil {
		t.Fatal("failed ngrok launch accepted")
	}
	if strings.Contains(err.Error()+output.String(), old.Tunnel.NgrokToken) {
		t.Fatal("startup error leaked token")
	}
	if a.Store.Config().PublicURL != old.PublicURL || a.Tunnel.Status(a.Store).Running {
		t.Fatal("failed startup changed URL or left child running")
	}
	for _, addr := range []string{old.Listen, old.AdminListen} {
		l, err := net.Listen("tcp", addr)
		if err != nil {
			t.Fatal("failed startup did not release app port", err)
		}
		l.Close()
	}
}

func TestLauncherCancellationCleansUpAndMissingTokenDoesNotLaunch(t *testing.T) {
	a := launcherFixture(t, "hang")
	ctx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
	defer cancel()
	if err := a.RunWithNgrok(ctx, io.Discard); err == nil {
		t.Fatal("cancelled launch accepted")
	}
	if a.Tunnel.Status(a.Store).Running {
		t.Fatal("cancelled launch left ngrok running")
	}
	c := a.Store.Config()
	c.Tunnel.NgrokToken = ""
	// Update preserves blank tokens; seed a separate private configuration.
	dir := t.TempDir()
	if err := saveJSON(filepath.Join(dir, "config.json"), c); err != nil {
		t.Fatal(err)
	}
	s, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err = NewApp(s).RunWithNgrok(context.Background(), io.Discard); err == nil || !strings.Contains(err.Error(), "Authtoken") {
		t.Fatal("missing token was not explained", err)
	}
}

func TestLauncherEndpointFiltersAndOlderAgent(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(fmt.Sprint(legacy), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if legacy && r.URL.Path == "/api/endpoints" {
					http.NotFound(w, r)
					return
				}
				if legacy {
					io.WriteString(w, `{"tunnels":[{"public_url":"https://valid.example.com/","config":{"addr":"127.0.0.1:8765"}}]}`)
				} else {
					io.WriteString(w, `{"endpoints":[{"url":"https://admin.example.com","upstream":{"url":"http://127.0.0.1:8766"}},{"url":"http://insecure.example.com","upstream":{"url":"http://127.0.0.1:8765"}},{"url":"https://valid.example.com/","upstream":{"url":"http://127.0.0.1:8765"}}]}`)
				}
			}))
			defer server.Close()
			got, err := ngrokEndpoint(context.Background(), server.Client(), server.URL, "127.0.0.1:8765")
			if err != nil || got != "https://valid.example.com" {
				t.Fatal(got, err)
			}
		})
	}
}

func TestLauncherDownloadIsAtomicAndRejectsBadArchives(t *testing.T) {
	for _, kind := range []string{"valid", "traversal", "corrupt", "http-error"} {
		t.Run(kind, func(t *testing.T) {
			var content bytes.Buffer
			z := zip.NewWriter(&content)
			name := "ngrok.exe"
			if kind == "traversal" {
				name = "../ngrok.exe"
			}
			f, _ := z.Create(name)
			io.WriteString(f, "synthetic-executable")
			z.Close()
			if kind == "corrupt" {
				content.Reset()
				content.WriteString("bad download")
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if kind == "http-error" {
					w.WriteHeader(503)
					return
				}
				w.Write(content.Bytes())
			}))
			defer server.Close()
			dir := t.TempDir()
			path := filepath.Join(dir, "bin", "ngrok.exe")
			err := downloadNgrok(context.Background(), server.Client(), server.URL, path)
			if kind == "valid" {
				data, e := os.ReadFile(path)
				if err != nil || e != nil || string(data) != "synthetic-executable" {
					t.Fatal("valid download failed", err, e)
				}
			} else {
				if err == nil {
					t.Fatal("invalid download accepted")
				}
				if _, e := os.Stat(path); !os.IsNotExist(e) {
					t.Fatal("partial executable was installed")
				}
			}
			matches, _ := filepath.Glob(filepath.Join(dir, "bin", ".ngrok-*"))
			if len(matches) != 0 {
				t.Fatal("download temporary files left behind")
			}
		})
	}
}
