package bridge

import (
	"context"
	"embed"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

//go:embed web/*
var webFiles embed.FS

type App struct {
	Store               *Store
	OAuth               *OAuth
	Approvals           Approvals
	Tunnel              Tunnel
	fileMu              sync.Mutex
	auditMu             sync.Mutex
	auditLog            []AuditEntry
	auditStorageError   string
	auditStorageBlocked bool
	toolSlots           chan struct{}
	ctx                 context.Context
	diagnostics         requestDiagnostics
}

func NewApp(s *Store) *App {
	a := &App{Store: s, OAuth: NewOAuth(s), auditLog: []AuditEntry{}, toolSlots: make(chan struct{}, 8), ctx: context.Background()}
	a.diagnostics.started = time.Now()
	a.loadAudit()
	return a
}
func secureHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		locale := requestLocale(r)
		w.Header().Set("Content-Language", locale)
		w.Header().Set("Vary", "Accept-Language, Cookie")
		if query := r.URL.Query().Get("lang"); strings.HasPrefix(r.URL.Path, "/oauth/") && (query == "en" || query == "zh-CN") {
			http.SetCookie(w, &http.Cookie{Name: "webgemini-language", Value: locale, Path: "/oauth", MaxAge: 31536000, HttpOnly: true, Secure: r.TLS != nil || !strings.HasPrefix(r.Host, "127.0.0.1:"), SameSite: http.SameSiteLaxMode})
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
		next.ServeHTTP(w, r)
	})
}
func (a *App) PublicHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { jsonResponse(w, 200, map[string]string{"status": "ok"}) })
	mux.HandleFunc("GET /.well-known/oauth-protected-resource", a.OAuth.Metadata)
	mux.HandleFunc("GET /.well-known/oauth-protected-resource/mcp", a.OAuth.Metadata)
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", a.OAuth.Metadata)
	mux.HandleFunc("POST /oauth/register", a.OAuth.Register)
	mux.HandleFunc("GET /oauth/authorize", a.OAuth.Authorize)
	mux.HandleFunc("POST /oauth/authorize", a.OAuth.Authorize)
	mux.HandleFunc("GET /oauth/complete", a.OAuth.Complete)
	mux.HandleFunc("POST /oauth/token", a.OAuth.Token)
	mux.HandleFunc("POST /oauth/revoke", a.OAuth.Revoke)
	mux.HandleFunc("GET /auth.css", func(w http.ResponseWriter, r *http.Request) {
		b, _ := webFiles.ReadFile("web/auth.css")
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		_, _ = w.Write(b)
	})
	stream := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server { return a.MCPServer(r.Context()) }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, DisableLocalhostProtection: true, MaxRequestBodyBytes: 3 * 1024 * 1024, PropagateRequestCancellation: true})
	mux.Handle("/mcp", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		kind, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
		auth := "missing_or_unsupported"
		if ok && strings.EqualFold(kind, "Bearer") {
			auth = a.OAuth.tokenStatus(token)
		}
		noteRequest(r.Context(), func(entry *httpDiagnostic) { entry.Auth = auth })
		if auth != "bearer" && auth != "oauth" {
			u := a.Store.Config().PublicURL
			challenge := fmt.Sprintf(`Bearer resource_metadata="%s/.well-known/oauth-protected-resource/mcp"`, u)
			if ok && strings.EqualFold(kind, "Bearer") && token != "" {
				challenge += `, error="invalid_token"`
			}
			w.Header().Set("WWW-Authenticate", challenge)
			oauthError(w, 401, "invalid_token", "需要有效的 Bearer 或 OAuth 访问令牌")
			return
		}
		stream.ServeHTTP(w, r)
	}))
	return a.tracePublic(secureHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cfg := a.Store.Config()
		u, _ := url.Parse(cfg.PublicURL)
		// Replace SDK localhost protection with an explicit tunnel-aware Host allowlist.
		if r.Host != cfg.Listen && (u == nil || u.Host == "" || r.Host != u.Host) {
			noteRequest(r.Context(), func(entry *httpDiagnostic) { entry.Auth = "host_rejected" })
			localizedHTTPError(w, "不允许的 Host", 403)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && origin != cfg.PublicURL && origin != "http://"+cfg.Listen {
			// OAuth starts with cross-site navigation. Privacy-sensitive redirects
			// may also make the consent form's Origin opaque ("null"). This form
			// uses no ambient login cookies: Authorize still requires a single-use
			// flow nonce and the explicitly entered owner secret before granting.
			authorizePage := r.URL.Path == "/oauth/authorize"
			navigation := authorizePage && (r.Method == http.MethodGet || r.Method == http.MethodHead)
			// The return ticket is single-use and contains no ambient authority.
			returnNavigation := r.URL.Path == "/oauth/complete" && r.Method == http.MethodGet
			opaqueConsent := authorizePage && r.Method == http.MethodPost && origin == "null"
			if !navigation && !opaqueConsent && !returnNavigation {
				noteRequest(r.Context(), func(entry *httpDiagnostic) { entry.Auth = "origin_rejected" })
				localizedHTTPError(w, "不允许的 Origin", 403)
				return
			}
		}
		mux.ServeHTTP(w, r)
	})))
}
func (a *App) AdminHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /i18n.js", serveLanguageScript)
	assets, _ := fs.Sub(webFiles, "web")
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			localizedHTTPError(w, "Method Not Allowed", http.StatusMethodNotAllowed)
			return
		}
		http.FileServer(http.FS(assets)).ServeHTTP(w, r)
	}))
	api := http.NewServeMux()
	api.HandleFunc("GET /api/diagnostics", func(w http.ResponseWriter, r *http.Request) {
		jsonResponse(w, 200, map[string]any{"http": a.diagnostics.snapshot(), "oauth": a.OAuth.diagnosticSummary(), "active_tools": len(a.toolSlots), "pending_approvals": len(a.Approvals.List())})
	})
	api.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		c := a.Store.Config()
		hasNgrok, hasFRP := c.Tunnel.NgrokToken != "", c.Tunnel.FRPToken != ""
		c.Tunnel.NgrokToken = ""
		c.Tunnel.FRPToken = ""
		a.auditMu.Lock()
		audit := append([]AuditEntry{}, a.auditLog...)
		storageError := a.auditStorageError
		a.auditMu.Unlock()
		jsonResponse(w, 200, map[string]any{"config": c, "tunnel": a.Tunnel.Status(a.Store), "approvals": a.Approvals.List(), "audit": audit, "audit_storage_error": storageError, "oauth_storage_error": a.OAuth.StorageError(), "ngrok_token_saved": hasNgrok, "frp_token_saved": hasFRP})
	})
	api.HandleFunc("PUT /api/config", func(w http.ResponseWriter, r *http.Request) {
		var c Config
		if err := decodeJSON(w, r, &c); err != nil {
			jsonResponse(w, 400, map[string]string{"error": err.Error()})
			return
		}
		if a.Tunnel.Status(a.Store).Running {
			jsonResponse(w, 409, map[string]string{"error": "保存配置前请先停止隧道"})
			return
		}
		a.fileMu.Lock()
		old := a.Store.Config()
		err := a.Store.Update(c)
		a.fileMu.Unlock()
		if err != nil {
			jsonResponse(w, 400, map[string]string{"error": err.Error()})
			return
		}
		a.invalidateChangedApprovals(old, a.Store.Config())
		if c.PublicURL != old.PublicURL {
			if err := a.OAuth.RevokeAll(); err != nil {
				jsonResponse(w, 500, map[string]string{"error": "连接设置已保存，但认证记录写入失败，请检查管理页提示。"})
				return
			}
		}
		jsonResponse(w, 200, map[string]bool{"saved": true})
	})
	api.HandleFunc("GET /api/credentials", func(w http.ResponseWriter, r *http.Request) {
		s := a.Store.Secrets()
		jsonResponse(w, 200, map[string]string{"bearer": s.Bearer, "owner": s.Owner, "client_id": s.ClientID, "client_secret": s.ClientSecret})
	})
	api.HandleFunc("POST /api/rotate", func(w http.ResponseWriter, r *http.Request) {
		if _, err := a.Store.Rotate(); err != nil {
			jsonResponse(w, 500, map[string]string{"error": err.Error()})
			return
		}
		if err := a.OAuth.RevokeAll(); err != nil {
			jsonResponse(w, 500, map[string]string{"error": "连接密钥已更新，但认证记录写入失败，请检查管理页提示。"})
			return
		}
		jsonResponse(w, 200, map[string]bool{"rotated": true})
	})
	api.HandleFunc("POST /api/approvals/{id}", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Allow bool `json:"allow"`
		}
		if err := decodeJSON(w, r, &in); err != nil {
			jsonResponse(w, 400, map[string]string{"error": err.Error()})
			return
		}
		if !a.Approvals.Decide(r.PathValue("id"), in.Allow) {
			jsonResponse(w, 404, map[string]string{"error": "命令已过期或已处理"})
			return
		}
		jsonResponse(w, 200, map[string]bool{"decided": true})
	})
	api.HandleFunc("GET /api/tunnel/config", func(w http.ResponseWriter, r *http.Request) {
		name, data, err := TunnelFile(a.Store.Config())
		if err != nil {
			jsonResponse(w, 400, map[string]string{"error": err.Error()})
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
		_, _ = w.Write([]byte(data))
	})
	api.HandleFunc("POST /api/tunnel/start", func(w http.ResponseWriter, r *http.Request) {
		if err := a.Tunnel.Start(a.ctx, a.Store); err != nil {
			jsonResponse(w, 400, map[string]string{"error": err.Error()})
			return
		}
		jsonResponse(w, 200, map[string]bool{"started": true})
	})
	api.HandleFunc("POST /api/tunnel/stop", func(w http.ResponseWriter, r *http.Request) {
		a.Tunnel.Stop()
		jsonResponse(w, 200, map[string]bool{"stopped": true})
	})
	mux.Handle("/api/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !equalSecret(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), a.Store.Secrets().Admin) {
			jsonResponse(w, 401, map[string]string{"error": "管理密钥无效，请输入启动窗口中显示的密钥"})
			return
		}
		api.ServeHTTP(w, r)
	}))
	return secureHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cfg := a.Store.Config()
		h, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil || !net.ParseIP(h).IsLoopback() || r.Host != cfg.AdminListen {
			localizedHTTPError(w, "管理页仅限本机直接访问", 403)
			return
		}
		if r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("Forwarded") != "" || r.Header.Get("X-Forwarded-Host") != "" {
			localizedHTTPError(w, "管理页禁止通过隧道或代理访问", 403)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+cfg.AdminListen {
			localizedHTTPError(w, "不允许的 Origin", 403)
			return
		}
		mux.ServeHTTP(w, r)
	}))
}

func (a *App) Run(ctx context.Context) error {
	return a.run(ctx, nil)
}

// RunWithNgrok reserves both app ports first, prepares the public URL, then
// starts serving. A second launcher cannot start another tunnel for this app.
func (a *App) RunWithNgrok(ctx context.Context, progress io.Writer) error {
	return a.run(ctx, func() error {
		oldURL := a.Store.Config().PublicURL
		if err := a.Tunnel.StartNgrok(ctx, a.Store, progress); err != nil {
			return err
		}
		if oldURL != a.Store.Config().PublicURL {
			return a.OAuth.RevokeAll()
		}
		return nil
	})
}

func (a *App) run(ctx context.Context, prepare func() error) error {
	a.ctx = ctx
	c := a.Store.Config()
	pub, err := net.Listen("tcp", c.Listen)
	if err != nil {
		return err
	}
	defer pub.Close()
	admin, err := net.Listen("tcp", c.AdminListen)
	if err != nil {
		return err
	}
	defer admin.Close()
	defer a.Tunnel.Stop()
	if prepare != nil {
		if err := prepare(); err != nil {
			return err
		}
	}
	servers := []*http.Server{{Handler: a.PublicHandler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 * 1024, BaseContext: func(net.Listener) context.Context { return ctx }}, {Handler: a.AdminHandler(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 16 * 1024, BaseContext: func(net.Listener) context.Context { return ctx }}}
	errs := make(chan error, 2)
	go func() { errs <- servers[0].Serve(pub) }()
	go func() { errs <- servers[1].Serve(admin) }()
	var result error
	select {
	case <-ctx.Done():
	case result = <-errs:
	}
	a.Tunnel.Stop()
	shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, s := range servers {
		_ = s.Shutdown(shutdown)
	}
	if result == http.ErrServerClosed {
		return nil
	}
	return result
}
