package bridge

import (
	"os"
	"path/filepath"
	"testing"
)

func fixture(t *testing.T) *App {
	t.Helper()
	s, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c := s.Config()
	c.Workspaces = []Workspace{{Name: "project", Path: t.TempDir(), Read: true, Write: true, Bash: "approve"}}
	c.PublicURL = "https://test.example.com"
	if err = s.Update(c); err != nil {
		t.Fatal(err)
	}
	return NewApp(s)
}
func TestConfigValidation(t *testing.T) {
	a := fixture(t)
	cases := map[string]func(*Config){
		"outside listen":  func(c *Config) { c.Listen = "0.0.0.0:8765" },
		"private config":  func(c *Config) { c.Workspaces[0].Path = filepath.Dir(a.Store.Dir) },
		"overlap":         func(c *Config) { w := c.Workspaces[0]; w.Name = "duplicate"; c.Workspaces = append(c.Workspaces, w) },
		"duplicate name":  func(c *Config) { w := c.Workspaces[0]; w.Path = t.TempDir(); c.Workspaces = append(c.Workspaces, w) },
		"read only bash":  func(c *Config) { c.Workspaces[0].Write = false },
		"invalid bash":    func(c *Config) { c.Workspaces[0].Bash = "unexpected" },
		"read only allow": func(c *Config) { c.Workspaces[0].Bash = BashAllow; c.Workspaces[0].Write = false },
		"relative path":   func(c *Config) { c.Workspaces[0].Path = "relative" },
		"http public":     func(c *Config) { c.PublicURL = "http://test.example.com" },
		"public path":     func(c *Config) { c.PublicURL = "https://test.example.com/mcp" },
		"redirect":        func(c *Config) { c.RedirectURIs = []string{"https://user:pass@example.com/cb"} },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			c := a.Store.Config()
			mutate(&c)
			if a.Store.Update(c) == nil {
				t.Fatal("invalid config accepted")
			}
		})
	}
	c := a.Store.Config()
	c.Timeout = 601
	if err := a.Store.Update(c); err != nil || a.Store.Config().Timeout != 0 {
		t.Fatal("legacy timeout should be ignored for Pi compatibility", err)
	}
	c.Tunnel.NgrokToken = "ngrok-secret"
	if err := a.Store.Update(c); err != nil {
		t.Fatal(err)
	}
	c.Tunnel.NgrokToken = ""
	if err := a.Store.Update(c); err != nil {
		t.Fatal(err)
	}
	if a.Store.Config().Tunnel.NgrokToken != "ngrok-secret" {
		t.Fatal("blank field erased secret")
	}
	copied := a.Store.Config()
	copied.Workspaces[0].Name = "changed"
	if a.Store.Config().Workspaces[0].Name != "project" {
		t.Fatal("snapshot mutated stored config")
	}
	reopened, err := OpenStore(a.Store.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Secrets() != a.Store.Secrets() {
		t.Fatal("secrets changed on restart")
	}
	old := a.Store.Secrets()
	next, err := a.Store.Rotate()
	if err != nil {
		t.Fatal(err)
	}
	if old.Bearer == next.Bearer || old.Admin != next.Admin {
		t.Fatal("incorrect credential rotation")
	}
}

func TestConfigBashPermissionLevelsPersist(t *testing.T) {
	a := fixture(t)
	for _, mode := range []string{BashDisabled, BashApprove, BashAllow} {
		c := a.Store.Config()
		c.Workspaces[0].Bash = mode
		if err := a.Store.Update(c); err != nil {
			t.Fatal(mode, err)
		}
		reopened, err := OpenStore(a.Store.Dir)
		if err != nil || reopened.Config().Workspaces[0].Bash != mode {
			t.Fatal("Bash policy did not survive reopen", mode, err)
		}
	}
}
func TestConfigCorruptionDoesNotResetSecrets(t *testing.T) {
	s, e := OpenStore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	p := filepath.Join(s.Dir, "secrets.json")
	if e = os.WriteFile(p, []byte(`{}`), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = OpenStore(s.Dir); e == nil {
		t.Fatal("corrupt secrets accepted")
	}
}
