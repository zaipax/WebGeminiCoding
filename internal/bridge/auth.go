package bridge

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"html/template"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

type oauthClient struct {
	ID        string
	Secret    string
	Redirects []string
	Method    string
}
type authFlow struct {
	Client    string
	Redirect  string
	Challenge string
	State     string
	Resource  string
	Expires   time.Time
}
type authToken struct {
	Client  string
	Family  string
	Expires time.Time
}
type oauthReturn struct {
	Target  string
	Expires time.Time
}
type OAuth struct {
	mu             sync.Mutex
	store          *Store
	clients        map[string]oauthClient
	flows          map[string]authFlow
	codes          map[string]authFlow
	access         map[string]authToken
	refresh        map[string]authToken
	returns        map[string]oauthReturn
	window         time.Time
	attempts       int
	storageKey     [32]byte
	storageBinding string
	storageError   string
	storageBlocked bool
}

func NewOAuth(s *Store) *OAuth {
	o := &OAuth{store: s, clients: map[string]oauthClient{}, flows: map[string]authFlow{}, codes: map[string]authFlow{}, access: map[string]authToken{}, refresh: map[string]authToken{}, returns: map[string]oauthReturn{}}
	o.storageKey, o.storageBinding = o.currentStorageIdentity()
	o.loadState()
	return o
}
func digest(s string) string {
	b := sha256.Sum256([]byte(s))
	return base64.RawURLEncoding.EncodeToString(b[:])
}
func (o *OAuth) RevokeAll() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.syncStorageIdentityLocked()
	if err := o.store.invalidateOAuth(); err != nil {
		o.storageError = "撤销授权记录保存失败，请检查配置目录权限或磁盘空间后重试。"
		return err
	}
	o.syncStorageIdentityLocked()
	clear(o.access)
	clear(o.refresh)
	clear(o.codes)
	clear(o.flows)
	clear(o.returns)
	// This explicit owner action may reset a damaged session file.
	o.storageBlocked = false
	return o.persistStateLocked()
}
func (o *OAuth) Valid(t string) bool {
	status := o.tokenStatus(t)
	return status == "bearer" || status == "oauth"
}

func (o *OAuth) tokenStatus(t string) string {
	if t == "" {
		return "missing_token"
	}
	if equalSecret(t, o.store.Secrets().Bearer) {
		return "bearer"
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.syncStorageIdentityLocked()
	if o.storageBlocked {
		return "state_unavailable"
	}
	v, ok := o.access[digest(t)]
	if !ok {
		return "unknown_token"
	}
	if !time.Now().Before(v.Expires) {
		return "expired_token"
	}
	return "oauth"
}
func jsonResponse(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(localizeReply(v, w.Header().Get("Content-Language")))
}
func oauthError(w http.ResponseWriter, status int, code, description string) {
	if writer, ok := w.(*diagnosticWriter); ok {
		noteRequest(writer.ctx, func(entry *httpDiagnostic) { entry.ErrorCode = code })
	}
	if status == http.StatusServiceUnavailable {
		w.Header().Set("Retry-After", "30")
	}
	jsonResponse(w, status, map[string]string{"error": code, "error_description": description})
}

func (o *OAuth) rate(w http.ResponseWriter) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.syncStorageIdentityLocked()
	if o.storageBlocked {
		oauthError(w, 503, "temporarily_unavailable", "认证记录不可用，请在本机管理页查看原因")
		return false
	}
	now := time.Now()
	if now.Sub(o.window) > time.Minute {
		o.window = now
		o.attempts = 0
	}
	o.attempts++
	for k, v := range o.flows {
		if now.After(v.Expires) {
			delete(o.flows, k)
		}
	}
	for k, v := range o.codes {
		if now.After(v.Expires) {
			delete(o.codes, k)
		}
	}
	for k, v := range o.access {
		if now.After(v.Expires) {
			delete(o.access, k)
		}
	}
	for k, v := range o.refresh {
		if now.After(v.Expires) {
			delete(o.refresh, k)
		}
	}
	for k, v := range o.returns {
		if now.After(v.Expires) {
			delete(o.returns, k)
		}
	}
	if o.attempts > 120 {
		w.Header().Set("Retry-After", "60")
		oauthError(w, 429, "temporarily_unavailable", "请求过多，请一分钟后重试")
		return false
	}
	return true
}
func (o *OAuth) Metadata(w http.ResponseWriter, r *http.Request) {
	u := o.store.Config().PublicURL
	if u == "" {
		oauthError(w, 503, "temporarily_unavailable", "请先在本机管理页配置公网 HTTPS 地址")
		return
	}
	if strings.HasPrefix(r.URL.Path, "/.well-known/oauth-protected-resource") {
		jsonResponse(w, 200, map[string]any{"resource": u + "/mcp", "authorization_servers": []string{u}, "scopes_supported": []string{"mcp"}, "bearer_methods_supported": []string{"header"}})
		return
	}
	jsonResponse(w, 200, map[string]any{"issuer": u, "authorization_endpoint": u + "/oauth/authorize", "token_endpoint": u + "/oauth/token", "registration_endpoint": u + "/oauth/register", "revocation_endpoint": u + "/oauth/revoke", "response_types_supported": []string{"code"}, "grant_types_supported": []string{"authorization_code", "refresh_token"}, "code_challenge_methods_supported": []string{"S256"}, "token_endpoint_auth_methods_supported": []string{"none", "client_secret_post", "client_secret_basic"}, "scopes_supported": []string{"mcp"}})
}

func (o *OAuth) allowedRedirect(s string) bool {
	u, e := url.Parse(s)
	if e != nil || u.Scheme != "https" || u.User != nil || u.Fragment != "" || u.Port() != "" {
		return false
	}
	for _, v := range o.store.Config().RedirectURIs {
		if s == v {
			return true
		}
	}
	switch u.Host {
	case "oauth-redirect.googleusercontent.com", "oauth-redirect-sandbox.googleusercontent.com", "oauth-redirect-test.googleusercontent.com":
		return (strings.HasPrefix(u.Path, "/r/") || strings.HasPrefix(u.Path, "/a/")) && len(u.Path) > 3 && u.RawQuery == ""
	}
	return false
}

func decodeJSON(w http.ResponseWriter, r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 3*1024*1024)
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return err
	}
	var extra any
	if err := d.Decode(&extra); errors.Is(err, io.EOF) {
		return nil
	}
	return errors.New("请求只能包含一个 JSON 对象")
}
func (o *OAuth) Register(w http.ResponseWriter, r *http.Request) {
	if !o.rate(w) {
		return
	}
	var in struct {
		Redirects       []string `json:"redirect_uris"`
		Method          string   `json:"token_endpoint_auth_method"`
		Name            string   `json:"client_name"`
		GrantTypes      []string `json:"grant_types"`
		ResponseTypes   []string `json:"response_types"`
		Scope           string   `json:"scope"`
		ClientURI       string   `json:"client_uri"`
		LogoURI         string   `json:"logo_uri"`
		SoftwareID      string   `json:"software_id"`
		SoftwareVersion string   `json:"software_version"`
	}
	if err := decodeJSON(w, r, &in); err != nil || len(in.Redirects) == 0 || len(in.Redirects) > 10 {
		oauthError(w, 400, "invalid_client_metadata", "需要 1 到 10 个受信任的 redirect_uris")
		return
	}
	for _, v := range in.Redirects {
		if !o.allowedRedirect(v) {
			oauthError(w, 400, "invalid_redirect_uri", "仅接受 Google 官方回调，其他地址需在本机管理页精确配置")
			return
		}
	}
	if in.Method == "" {
		in.Method = "client_secret_basic"
	}
	if in.Method != "none" && in.Method != "client_secret_post" && in.Method != "client_secret_basic" {
		oauthError(w, 400, "invalid_client_metadata", "不支持该客户端认证方式")
		return
	}
	c := oauthClient{randomToken(), "", in.Redirects, in.Method}
	if in.Method != "none" {
		c.Secret = randomToken()
	}
	o.mu.Lock()
	if len(o.clients) >= 64 {
		o.mu.Unlock()
		oauthError(w, 429, "temporarily_unavailable", "动态客户端已满，请使用已有客户端或静态客户端")
		return
	}
	o.clients[c.ID] = c
	if err := o.persistStateLocked(); err != nil {
		delete(o.clients, c.ID)
		o.mu.Unlock()
		oauthError(w, 503, "temporarily_unavailable", "客户端注册保存失败，请检查本机管理页后重试")
		return
	}
	o.mu.Unlock()
	out := map[string]any{"client_id": c.ID, "redirect_uris": c.Redirects, "token_endpoint_auth_method": c.Method, "grant_types": []string{"authorization_code", "refresh_token"}, "response_types": []string{"code"}, "scope": "mcp"}
	if c.Secret != "" {
		out["client_secret"] = c.Secret
		out["client_secret_expires_at"] = 0
	}
	jsonResponse(w, 201, out)
}
func (o *OAuth) client(id string) (oauthClient, bool) {
	s := o.store.Secrets()
	if equalSecret(id, s.ClientID) {
		return oauthClient{ID: s.ClientID, Secret: s.ClientSecret, Method: "client_secret_post"}, true
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.syncStorageIdentityLocked()
	c, ok := o.clients[id]
	return c, ok
}

var challengePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
var verifierPattern = regexp.MustCompile(`^[A-Za-z0-9._~-]{43,128}$`)
var consent = template.Must(template.New("consent").Funcs(template.FuncMap{"tr": uiText}).Parse(`<!doctype html><html lang="{{.Lang}}"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>{{tr .Lang "连接本机工作区"}}</title><link rel="stylesheet" href="/auth.css"></head><body><main><nav class="languages" aria-label="Language / 语言"><a href="{{.EnglishURL}}" lang="en">English</a><a href="{{.ChineseURL}}" lang="zh-CN">简体中文</a></nav><p>WebGeminiCoding</p><h1>{{tr .Lang "允许 Gemini 连接本机"}}</h1><p>{{tr .Lang "连接后，它可以使用管理页中开放的目录与工具。"}}</p><p>{{tr .Lang "回调地址："}} <code>{{.Redirect}}</code></p><form method="post" action="/oauth/authorize"><input type="hidden" name="flow" value="{{.ID}}"><input type="hidden" name="lang" value="{{.Lang}}"><label for="secret">{{tr .Lang "连接确认密钥"}}</label><input id="secret" name="owner_secret" type="password" required autocomplete="off"><p>{{tr .Lang "在本机管理页的“连接设置”中查看。请勿把此密钥发送给 Gemini。"}}</p><button name="decision" value="allow">{{tr .Lang "允许连接"}}</button><button name="decision" value="deny" formnovalidate>{{tr .Lang "取消"}}</button></form></main></body></html>`))
var returnPage = template.Must(template.New("return").Funcs(template.FuncMap{"tr": uiText}).Parse(`<!doctype html><html lang="{{.Lang}}"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><meta http-equiv="refresh" content="0;url={{.Target}}"><title>{{tr .Lang "正在返回连接页面"}}</title><link rel="stylesheet" href="/auth.css"></head><body><main><p>WebGeminiCoding</p><h1>{{tr .Lang "正在返回连接页面"}}</h1><p>{{tr .Lang "如果没有自动跳转，请点击下面的链接。"}}</p><a id="continue-link" href="{{.Target}}">{{tr .Lang "继续返回 Gemini 或客户端"}}</a></main></body></html>`))

func (o *OAuth) Authorize(w http.ResponseWriter, r *http.Request) {
	if !o.rate(w) {
		return
	}
	if r.Method == "POST" {
		r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
		if r.ParseForm() != nil {
			oauthError(w, 400, "invalid_request", "表单无效")
			return
		}
		if locale := r.PostForm.Get("lang"); locale == "en" || locale == "zh-CN" {
			w.Header().Set("Content-Language", locale)
		}
		id := r.PostForm.Get("flow")
		o.mu.Lock()
		f, ok := o.flows[id]
		delete(o.flows, id)
		o.mu.Unlock()
		if !ok || time.Now().After(f.Expires) {
			oauthError(w, 400, "invalid_request", "授权页面已过期，请重新连接")
			return
		}
		if r.PostForm.Get("decision") == "deny" {
			o.redirect(w, r, f, "error", "access_denied")
			return
		}
		if !equalSecret(r.PostForm.Get("owner_secret"), o.store.Secrets().Owner) {
			oauthError(w, 403, "access_denied", "确认密钥错误，请从 Gemini 重新发起连接")
			return
		}
		code := randomToken()
		f.Expires = time.Now().Add(time.Minute)
		o.mu.Lock()
		o.codes[digest(code)] = f
		o.mu.Unlock()
		o.redirect(w, r, f, "code", code)
		return
	}
	q := r.URL.Query()
	c, ok := o.client(q.Get("client_id"))
	redirect := q.Get("redirect_uri")
	valid := false
	if ok {
		if c.Redirects == nil {
			valid = o.allowedRedirect(redirect)
		} else {
			for _, v := range c.Redirects {
				if v == redirect {
					valid = true
				}
			}
		}
	}
	if !valid {
		oauthError(w, 400, "invalid_request", "客户端或回调地址无效")
		return
	}
	if q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" || !challengePattern.MatchString(q.Get("code_challenge")) {
		oauthError(w, 400, "invalid_request", "必须使用授权码与 PKCE S256")
		return
	}
	cfg := o.store.Config()
	resource := q.Get("resource")
	if cfg.PublicURL == "" || resource != "" && resource != cfg.PublicURL+"/mcp" {
		oauthError(w, 400, "invalid_target", "resource 必须指向本机 MCP 公网地址")
		return
	}
	if scope := q.Get("scope"); scope != "" && scope != "mcp" {
		oauthError(w, 400, "invalid_scope", "仅支持 mcp scope")
		return
	}
	f := authFlow{c.ID, redirect, q.Get("code_challenge"), q.Get("state"), cfg.PublicURL + "/mcp", time.Now().Add(5 * time.Minute)}
	id := randomToken()
	o.mu.Lock()
	if len(o.flows) >= 256 {
		o.mu.Unlock()
		oauthError(w, 429, "temporarily_unavailable", "等待授权的请求过多")
		return
	}
	o.flows[id] = f
	o.mu.Unlock()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'none'; style-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
	_ = consent.Execute(w, map[string]string{"ID": id, "Redirect": redirect, "Lang": requestLocale(r), "EnglishURL": languageURL(r, "en"), "ChineseURL": languageURL(r, "zh-CN")})
}
func (o *OAuth) redirect(w http.ResponseWriter, r *http.Request, f authFlow, key, value string) {
	u, _ := url.Parse(f.Redirect)
	q := u.Query()
	q.Set(key, value)
	if f.State != "" {
		q.Set("state", f.State)
	}
	u.RawQuery = q.Encode()
	// Commit a same-origin GET page before navigating to the client. Chromium
	// applies form-action to every HTTP redirect after a form submission,
	// including redirects made by the OAuth client's callback endpoint.
	ticket := randomToken()
	o.mu.Lock()
	o.returns[digest(ticket)] = oauthReturn{Target: u.String(), Expires: time.Now().Add(time.Minute)}
	o.mu.Unlock()
	http.Redirect(w, r, returnLanguageURL(ticket, w.Header().Get("Content-Language")), http.StatusSeeOther)
}

func (o *OAuth) Complete(w http.ResponseWriter, r *http.Request) {
	if !o.rate(w) {
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	key := digest(r.URL.Query().Get("ticket"))
	o.mu.Lock()
	target, ok := o.returns[key]
	delete(o.returns, key)
	o.mu.Unlock()
	if !ok || time.Now().After(target.Expires) {
		oauthError(w, 400, "invalid_request", "返回页面已过期，请回到 Gemini 重新发起连接")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'none'; style-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'")
	_ = returnPage.Execute(w, map[string]string{"Target": target.Target, "Lang": requestLocale(r)})
}

func (o *OAuth) authenticateClient(r *http.Request) (oauthClient, bool) {
	id, secret := r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
	basic := false
	if u, p, ok := r.BasicAuth(); ok {
		id, _ = url.QueryUnescape(u)
		secret, _ = url.QueryUnescape(p)
		basic = true
	}
	mode := "client_public"
	if basic {
		mode = "client_basic"
	} else if secret != "" {
		mode = "client_post"
	}
	noteRequest(r.Context(), func(entry *httpDiagnostic) { entry.Auth = mode })
	c, ok := o.client(id)
	if !ok {
		return c, false
	}
	if c.Method == "none" {
		return c, !basic && secret == ""
	}
	// The pre-registered client accepts either standard secret method.
	if c.ID != o.store.Secrets().ClientID && ((c.Method == "client_secret_basic") != basic) {
		return c, false
	}
	return c, equalSecret(secret, c.Secret)
}
func (o *OAuth) Token(w http.ResponseWriter, r *http.Request) {
	if !o.rate(w) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	if r.ParseForm() != nil {
		oauthError(w, 400, "invalid_request", "表单无效")
		return
	}
	grant := r.PostForm.Get("grant_type")
	if grant != "authorization_code" && grant != "refresh_token" {
		grant = "(other)"
	}
	noteRequest(r.Context(), func(entry *httpDiagnostic) { entry.Grant = grant })
	c, ok := o.authenticateClient(r)
	if !ok {
		oauthError(w, 401, "invalid_client", "客户端认证失败")
		return
	}
	resource := r.PostForm.Get("resource")
	if resource != "" && resource != o.store.Config().PublicURL+"/mcp" {
		oauthError(w, 400, "invalid_target", "resource 不匹配")
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.syncStorageIdentityLocked()
	now := time.Now()
	family := randomToken()
	codeKey := ""
	refreshKey := ""
	switch r.PostForm.Get("grant_type") {
	case "authorization_code":
		k := digest(r.PostForm.Get("code"))
		f, found := o.codes[k]
		v := r.PostForm.Get("code_verifier")
		if !found || now.After(f.Expires) || f.Client != c.ID || f.Redirect != r.PostForm.Get("redirect_uri") || !verifierPattern.MatchString(v) || !equalSecret(f.Challenge, digest(v)) || f.Resource != o.store.Config().PublicURL+"/mcp" {
			delete(o.codes, k)
			oauthError(w, 400, "invalid_grant", "授权码、回调地址或 PKCE 校验失败")
			return
		}
		codeKey = k
	case "refresh_token":
		k := digest(r.PostForm.Get("refresh_token"))
		t, found := o.refresh[k]
		if !found || now.After(t.Expires) || t.Client != c.ID {
			oauthError(w, 400, "invalid_grant", "刷新令牌无效或已使用")
			return
		}
		family = t.Family
		refreshKey = k
	default:
		oauthError(w, 400, "unsupported_grant_type", "仅支持 authorization_code 与 refresh_token")
		return
	}
	if len(o.access) >= maxOAuthTokens || (refreshKey == "" && len(o.refresh) >= maxOAuthTokens) {
		oauthError(w, 429, "temporarily_unavailable", "令牌数量已满")
		return
	}
	before := o.stateLocked()
	stableRefresh := refreshKey != "" && c.Method != "none"
	if refreshKey != "" && !stableRefresh {
		// Public clients retain single-use refresh rotation. Confidential clients
		// use Google's Persistent Linking contract: reuse the original refresh
		// credential and extend its expiry after authenticating the client secret.
		delete(o.refresh, refreshKey)
	}
	access, refresh := randomToken(), randomToken()
	if stableRefresh {
		refresh = r.PostForm.Get("refresh_token")
	}
	o.access[digest(access)] = authToken{c.ID, family, now.Add(time.Hour)}
	o.refresh[digest(refresh)] = authToken{c.ID, family, now.Add(30 * 24 * time.Hour)}
	if err := o.persistStateLocked(); err != nil {
		o.restoreStateLocked(before)
		oauthError(w, 503, "temporarily_unavailable", "认证记录保存失败，未签发新凭据，请检查本机管理页后重试")
		return
	}
	if codeKey != "" {
		delete(o.codes, codeKey)
	}
	jsonResponse(w, 200, map[string]any{"access_token": access, "token_type": "Bearer", "expires_in": 3600, "refresh_token": refresh, "scope": "mcp"})
}
func (o *OAuth) revokeFamilyLocked(f string) {
	for k, v := range o.access {
		if v.Family == f {
			delete(o.access, k)
		}
	}
	for k, v := range o.refresh {
		if v.Family == f {
			delete(o.refresh, k)
		}
	}
}
func (o *OAuth) Revoke(w http.ResponseWriter, r *http.Request) {
	if !o.rate(w) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16*1024)
	if r.ParseForm() != nil {
		oauthError(w, 400, "invalid_request", "表单无效")
		return
	}
	c, ok := o.authenticateClient(r)
	if !ok {
		oauthError(w, 401, "invalid_client", "客户端认证失败")
		return
	}
	k := digest(r.PostForm.Get("token"))
	o.mu.Lock()
	defer o.mu.Unlock()
	o.syncStorageIdentityLocked()
	before := o.stateLocked()
	if t, ok := o.access[k]; ok && t.Client == c.ID {
		o.revokeFamilyLocked(t.Family)
	}
	if t, ok := o.refresh[k]; ok && t.Client == c.ID {
		o.revokeFamilyLocked(t.Family)
	}
	if err := o.persistStateLocked(); err != nil {
		o.restoreStateLocked(before)
		oauthError(w, 503, "temporarily_unavailable", "撤销记录保存失败，请检查本机管理页后重试")
		return
	}
	w.WriteHeader(200)
}
