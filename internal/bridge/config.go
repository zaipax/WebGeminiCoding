package bridge

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
)

type Workspace struct {
	Name  string `json:"name"`
	Path  string `json:"path"`
	Read  bool   `json:"read"`
	Write bool   `json:"write"`
	Bash  string `json:"bash"` // disabled, approve, allow
}

const (
	BashDisabled = "disabled"
	BashApprove  = "approve"
	BashAllow    = "allow"
)

type TunnelConfig struct {
	Provider   string `json:"provider"`
	Executable string `json:"executable"`
	NgrokToken string `json:"ngrok_token,omitempty"`
	Server     string `json:"server"`
	Port       int    `json:"port"`
	FRPToken   string `json:"frp_token,omitempty"`
	Cert       string `json:"cert"`
	Key        string `json:"key"`
}

type Config struct {
	Listen       string       `json:"listen"`
	AdminListen  string       `json:"admin_listen"`
	PublicURL    string       `json:"public_url"`
	BashPath     string       `json:"bash_path"`
	Timeout      int          `json:"timeout_seconds"` // Legacy setting; ignored since Pi tool alignment.
	Workspaces   []Workspace  `json:"workspaces"`
	RedirectURIs []string     `json:"redirect_uris"`
	Tunnel       TunnelConfig `json:"tunnel"`
}

type Secrets struct {
	Admin        string `json:"admin"`
	Bearer       string `json:"bearer"`
	Owner        string `json:"owner"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	OAuthEpoch   string `json:"oauth_epoch,omitempty"`
}

type Store struct {
	mu      sync.RWMutex
	cfg     Config
	secrets Secrets
	Dir     string
}

func randomToken() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func equalSecret(a, b string) bool {
	return a != "" && b != "" && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func DefaultConfig() Config {
	bash := "/bin/bash"
	if runtime.GOOS == "windows" {
		bash = `C:\Program Files\Git\bin\bash.exe`
	}
	return Config{Listen: "127.0.0.1:8765", AdminListen: "127.0.0.1:8766", BashPath: bash,
		Workspaces: []Workspace{}, RedirectURIs: []string{}, Tunnel: TunnelConfig{Provider: "ngrok", Executable: "ngrok", Port: 7000}}
}

func OpenStore(dir string) (*Store, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(abs, 0700); err != nil {
		return nil, err
	}
	abs, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, err
	}
	s := &Store{Dir: abs, cfg: DefaultConfig()}
	if b, e := os.ReadFile(filepath.Join(abs, "config.json")); e == nil {
		if e = json.Unmarshal(b, &s.cfg); e != nil {
			return nil, fmt.Errorf("配置文件无效: %w", e)
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return nil, e
	}
	if err = s.validate(&s.cfg); err != nil {
		return nil, err
	}
	if b, e := os.ReadFile(filepath.Join(abs, "secrets.json")); e == nil {
		if e = json.Unmarshal(b, &s.secrets); e != nil {
			return nil, e
		}
	} else if errors.Is(e, os.ErrNotExist) {
		s.secrets = Secrets{Admin: randomToken(), Bearer: randomToken(), Owner: randomToken(), ClientID: "webgemini-" + randomToken()[:12], ClientSecret: randomToken()}
		if err = saveJSON(filepath.Join(abs, "secrets.json"), s.secrets); err != nil {
			return nil, err
		}
	} else {
		return nil, e
	}
	for _, v := range []string{s.secrets.Admin, s.secrets.Bearer, s.secrets.Owner, s.secrets.ClientSecret} {
		if len(v) < 32 {
			return nil, errors.New("密钥文件缺失或密钥过短")
		}
	}
	if err = saveJSON(filepath.Join(abs, "config.json"), s.cfg); err != nil {
		return nil, err
	}
	return s, nil
}

func saveJSON(path string, value any) error {
	b, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".settings-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(append(b, '\n'))
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

func (s *Store) Config() Config {
	s.mu.RLock()
	defer s.mu.RUnlock()
	c := s.cfg
	c.Workspaces = append([]Workspace{}, c.Workspaces...)
	c.RedirectURIs = append([]string{}, c.RedirectURIs...)
	return c
}
func (s *Store) Secrets() Secrets { s.mu.RLock(); defer s.mu.RUnlock(); return s.secrets }
func (s *Store) Update(c Config) error {
	if err := s.validate(&c); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.Listen != s.cfg.Listen || c.AdminListen != s.cfg.AdminListen {
		return errors.New("端口请修改配置文件并重启，界面不能修改监听端口")
	}
	// Empty secret fields mean preserve, so the UI never has to echo them.
	if c.Tunnel.NgrokToken == "" {
		c.Tunnel.NgrokToken = s.cfg.Tunnel.NgrokToken
	}
	if c.Tunnel.FRPToken == "" {
		c.Tunnel.FRPToken = s.cfg.Tunnel.FRPToken
	}
	if err := saveJSON(filepath.Join(s.Dir, "config.json"), c); err != nil {
		return err
	}
	s.cfg = c
	return nil
}
func (s *Store) Rotate() (Secrets, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.secrets
	n.Bearer = randomToken()
	n.Owner = randomToken()
	n.ClientSecret = randomToken()
	if err := saveJSON(filepath.Join(s.Dir, "secrets.json"), n); err != nil {
		return Secrets{}, err
	}
	s.secrets = n
	return n, nil
}

// Persist the revocation generation independently of the session snapshot.
// Once acknowledged, revoked sessions cannot return if saving that snapshot
// fails or an older encrypted snapshot remains on disk.
func (s *Store) invalidateOAuth() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.secrets
	next.OAuthEpoch = randomToken()
	if err := saveJSON(filepath.Join(s.Dir, "secrets.json"), next); err != nil {
		return err
	}
	s.secrets = next
	return nil
}

func within(parent, child string) bool {
	if runtime.GOOS == "windows" {
		parent = strings.ToLower(parent)
		child = strings.ToLower(child)
	}
	r, err := filepath.Rel(parent, child)
	return err == nil && r != ".." && !strings.HasPrefix(r, ".."+string(filepath.Separator)) && !filepath.IsAbs(r)
}

var workspaceName = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,48}$`)

func (s *Store) validate(c *Config) error {
	for _, addr := range []string{c.Listen, c.AdminListen} {
		h, p, err := net.SplitHostPort(addr)
		if err != nil || net.ParseIP(h) == nil || !net.ParseIP(h).IsLoopback() || p == "0" {
			return errors.New("监听地址必须为本机回环 IP 和非零端口")
		}
	}
	if c.Listen == c.AdminListen {
		return errors.New("MCP 与管理页需要不同端口")
	}
	// Execution timeout is now exclusively the Pi-compatible tool parameter.
	c.Timeout = 0
	if !filepath.IsAbs(c.BashPath) {
		return errors.New("Bash 路径必须为绝对路径")
	}
	if runtime.GOOS == "windows" && !strings.EqualFold(filepath.Base(c.BashPath), "bash.exe") {
		return errors.New("Windows 只接受 Git Bash 的 bash.exe")
	}
	if c.PublicURL != "" {
		u, err := url.Parse(c.PublicURL)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
			return errors.New("公网地址必须是 HTTPS 根地址，例如 https://example.ngrok.app")
		}
		c.PublicURL = strings.TrimSuffix(c.PublicURL, "/")
	}
	seen := map[string]bool{}
	for i := range c.Workspaces {
		w := &c.Workspaces[i]
		if !workspaceName.MatchString(w.Name) || seen[w.Name] {
			return errors.New("目录名称需唯一，只能使用字母、数字、横线和下划线")
		}
		seen[w.Name] = true
		if !filepath.IsAbs(w.Path) {
			return errors.New("目录必须为绝对路径")
		}
		p, err := filepath.EvalSymlinks(filepath.Clean(w.Path))
		if err != nil {
			return fmt.Errorf("目录不可用 %s: %w", w.Name, err)
		}
		st, err := os.Stat(p)
		if err != nil || !st.IsDir() {
			return fmt.Errorf("%s 不是可用目录", w.Name)
		}
		w.Path = p
		if within(p, s.Dir) || within(s.Dir, p) {
			return errors.New("不能开放程序的配置目录或其父目录，以免暴露密钥")
		}
		if w.Bash != BashDisabled && w.Bash != BashApprove && w.Bash != BashAllow {
			return errors.New("Bash 权限只能为 disabled（禁止）、approve（每次询问）或 allow（始终允许）")
		}
		if w.Bash != BashDisabled && (!w.Read || !w.Write) {
			return errors.New("允许 Bash 的目录必须同时开放读写；Bash 不提供只读隔离")
		}
		for j := 0; j < i; j++ {
			if within(c.Workspaces[j].Path, p) || within(p, c.Workspaces[j].Path) {
				return errors.New("开放的目录不能相互包含，避免权限冲突")
			}
		}
	}
	for _, r := range c.RedirectURIs {
		u, e := url.Parse(r)
		if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.Fragment != "" || u.User != nil {
			return errors.New("额外 OAuth 回调地址必须是完整 HTTPS 地址")
		}
	}
	if c.Tunnel.Provider != "ngrok" && c.Tunnel.Provider != "frp" {
		return errors.New("隧道只支持 ngrok 或 frp")
	}
	if c.Tunnel.Port < 1 || c.Tunnel.Port > 65535 {
		return errors.New("frp 端口无效")
	}
	return nil
}
