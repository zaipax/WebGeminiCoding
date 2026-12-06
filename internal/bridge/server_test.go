package bridge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func publicRequest(a *App, method, path, token, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://"+a.Store.Config().Listen+path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	w := httptest.NewRecorder()
	a.PublicHandler().ServeHTTP(w, r)
	return w
}
func adminRequest(a *App, method, path, token, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://"+a.Store.Config().AdminListen+path, strings.NewReader(body))
	r.RemoteAddr = "127.0.0.1:54321"
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	a.AdminHandler().ServeHTTP(w, r)
	return w
}
func TestHTTPAuthenticationAndPortSeparation(t *testing.T) {
	a := fixture(t)
	sec := a.Store.Secrets()
	for _, token := range []string{"", "wrong", sec.Admin} {
		if w := publicRequest(a, "POST", "/mcp", token, `{}`); w.Code != 401 {
			t.Fatalf("MCP auth: %d", w.Code)
		}
	}
	if w := publicRequest(a, "GET", "/api/credentials", sec.Bearer, ""); w.Code != 404 {
		t.Fatal("admin route exposed publicly")
	}
	for _, token := range []string{"", sec.Bearer} {
		if w := adminRequest(a, "GET", "/api/state", token, ""); w.Code != 401 {
			t.Fatal("admin secret bypassed")
		}
	}
	w := adminRequest(a, "GET", "/api/state", sec.Admin, "")
	if w.Code != 200 || strings.Contains(w.Body.String(), sec.Bearer) || strings.Contains(w.Body.String(), sec.Owner) {
		t.Fatal("state exposed secrets")
	}
	w = adminRequest(a, "GET", "/", "", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "开放目录") {
		t.Fatal("UI unavailable")
	}
	if w.Header().Get("Content-Security-Policy") == "" {
		t.Fatal("missing security headers")
	}
	for _, tc := range []struct{ host, origin, remote, forward string }{{"evil.example", "", "127.0.0.1:1", ""}, {a.Store.Config().AdminListen, "https://evil.example", "127.0.0.1:1", ""}, {a.Store.Config().AdminListen, "", "192.0.2.1:1", ""}, {a.Store.Config().AdminListen, "", "127.0.0.1:1", "1.2.3.4"}} {
		r := httptest.NewRequest("GET", "http://"+tc.host+"/api/state", nil)
		r.RemoteAddr = tc.remote
		r.Header.Set("Authorization", "Bearer "+sec.Admin)
		r.Header.Set("Origin", tc.origin)
		r.Header.Set("X-Forwarded-For", tc.forward)
		w = httptest.NewRecorder()
		a.AdminHandler().ServeHTTP(w, r)
		if w.Code != 403 {
			t.Fatalf("unsafe admin request accepted %d", w.Code)
		}
	}
	r := httptest.NewRequest("GET", "http://evil.example/healthz", nil)
	w = httptest.NewRecorder()
	a.PublicHandler().ServeHTTP(w, r)
	if w.Code != 403 {
		t.Fatal("public host injection accepted")
	}
	r = httptest.NewRequest("GET", "https://test.example.com/healthz", nil)
	w = httptest.NewRecorder()
	a.PublicHandler().ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatal("tunnel host rejected")
	}
}

type bearerTransport struct{ token string }

func (t bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+t.token)
	return http.DefaultTransport.RoundTrip(r)
}
func TestHTTPMCPEndToEnd(t *testing.T) {
	a := fixture(t)
	httpServer := httptest.NewUnstartedServer(a.PublicHandler())
	a.Store.mu.Lock()
	a.Store.cfg.Listen = httpServer.Listener.Addr().String()
	a.Store.mu.Unlock()
	httpServer.Start()
	defer httpServer.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	client := mcp.NewClient(&mcp.Implementation{Name: "integration", Version: "1"}, nil)
	session, e := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: httpServer.URL + "/mcp", HTTPClient: &http.Client{Transport: bearerTransport{a.Store.Secrets().Bearer}}}, nil)
	if e != nil {
		t.Fatal(e)
	}
	defer session.Close()
	tools, e := session.ListTools(ctx, nil)
	if e != nil || len(tools.Tools) != 5 {
		t.Fatalf("list tools: %v %v", tools, e)
	}
	for _, tc := range []struct {
		name    string
		args    map[string]any
		isError bool
	}{{"write", map[string]any{"workspace": "project", "path": "integration.txt", "content": "first"}, false}, {"edit", map[string]any{"workspace": "project", "path": "integration.txt", "oldText": "first", "newText": "second"}, false}, {"read", map[string]any{"workspace": "project", "path": "integration.txt"}, false}, {"read", map[string]any{"workspace": "project", "path": "../escape"}, true}} {
		r, e := session.CallTool(ctx, &mcp.CallToolParams{Name: tc.name, Arguments: tc.args})
		if e != nil || r.IsError != tc.isError {
			t.Fatalf("%s: %v %v", tc.name, r, e)
		}
		if tc.name == "read" && !tc.isError && !strings.Contains(r.Content[0].(*mcp.TextContent).Text, "second") {
			t.Fatal("MCP file edit not persisted")
		}
	}
	result := make(chan *mcp.CallToolResult, 1)
	errCh := make(chan error, 1)
	go func() {
		r, e := session.CallTool(ctx, &mcp.CallToolParams{Name: "bash", Arguments: map[string]any{"workspace": "project", "command": "printf mcp-approved"}})
		if e != nil {
			errCh <- e
		} else {
			result <- r
		}
	}()
	deadline := time.Now().Add(3 * time.Second)
	var pending []Approval
	for time.Now().Before(deadline) {
		pending = a.Approvals.List()
		if len(pending) > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(pending) != 1 {
		t.Fatal("MCP bash approval missing")
	}
	w := adminRequest(a, "POST", "/api/approvals/"+pending[0].ID, a.Store.Secrets().Admin, `{"allow":true}`)
	if w.Code != 200 {
		t.Fatalf("approve: %d %s", w.Code, w.Body.String())
	}
	select {
	case r := <-result:
		if r.IsError || !strings.Contains(r.Content[0].(*mcp.TextContent).Text, "mcp-approved") {
			t.Fatal("approved MCP command failed")
		}
	case e := <-errCh:
		t.Fatal(e)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	w = adminRequest(a, "GET", "/api/state", a.Store.Secrets().Admin, "")
	var state struct {
		Audit []AuditEntry `json:"audit"`
	}
	if e = json.Unmarshal(w.Body.Bytes(), &state); e != nil {
		t.Fatal(e)
	}
	if len(state.Audit) != 5 || strings.Contains(w.Body.String(), "mcp-approved") {
		t.Fatal("audit missing or includes command content")
	}
}
func TestHTTPConfigAndRotation(t *testing.T) {
	a := fixture(t)
	secret := a.Store.Secrets()
	c := a.Store.Config()
	c.Workspaces[0].Write = false
	c.Workspaces[0].Bash = "disabled"
	body, _ := json.Marshal(c)
	w := adminRequest(a, "PUT", "/api/config", secret.Admin, string(body))
	if w.Code != 200 {
		t.Fatalf("config update %d %s", w.Code, w.Body.String())
	}
	if _, e := a.writeFile(WriteArgs{"project", "x", "x"}); e == nil {
		t.Fatal("saved permissions ineffective")
	}
	w = adminRequest(a, "POST", "/api/rotate", secret.Admin, "")
	if w.Code != 200 || a.OAuth.Valid(secret.Bearer) {
		t.Fatal("rotation did not invalidate bearer")
	}
}

func TestHTTPLegacyProtocolCompatibility(t *testing.T) {
	a := fixture(t)
	for _, version := range []string{"2025-03-26", "2025-06-18", "2025-11-25"} {
		t.Run(version, func(t *testing.T) {
			body := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"` + version + `","capabilities":{},"clientInfo":{"name":"legacy-client","version":"1"}}}`
			w := publicRequest(a, "POST", "/mcp", a.Store.Secrets().Bearer, body)
			if w.Code != 200 || !strings.Contains(w.Body.String(), `"protocolVersion":"`+version+`"`) {
				t.Fatalf("initialize: %d %s", w.Code, w.Body.String())
			}
			r := httptest.NewRequest("POST", "http://"+a.Store.Config().Listen+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`))
			r.Header.Set("Authorization", "Bearer "+a.Store.Secrets().Bearer)
			r.Header.Set("MCP-Protocol-Version", version)
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Accept", "application/json, text/event-stream")
			w = httptest.NewRecorder()
			a.PublicHandler().ServeHTTP(w, r)
			if w.Code != 200 || !strings.Contains(w.Body.String(), `"name":"bash"`) {
				t.Fatalf("list: %d %s", w.Code, w.Body.String())
			}
		})
	}
}

func consentFlowThroughHTTP(t *testing.T, a *App, verifier, origin string) string {
	t.Helper()
	q := url.Values{
		"client_id":     {a.Store.Secrets().ClientID},
		"redirect_uri":  {"https://oauth-redirect.googleusercontent.com/r/origin-regression"},
		"response_type": {"code"}, "scope": {"mcp"}, "state": {"origin-regression-state"},
		"code_challenge": {digest(verifier)}, "code_challenge_method": {"S256"},
		"resource": {a.Store.Config().PublicURL + "/mcp"},
	}
	r := httptest.NewRequest(http.MethodGet, "http://"+a.Store.Config().Listen+"/oauth/authorize?"+q.Encode(), nil)
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	w := httptest.NewRecorder()
	a.PublicHandler().ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("OAuth navigation from %q: %d %s", origin, w.Code, w.Body.String())
	}
	match := regexp.MustCompile(`name="flow" value="([^"]+)"`).FindStringSubmatch(w.Body.String())
	if len(match) != 2 {
		t.Fatal("consent flow missing")
	}
	return match[1]
}

func opaqueConsentPost(a *App, values url.Values) *httptest.ResponseRecorder {
	r := formRequest("http://"+a.Store.Config().Listen+"/oauth/authorize", values)
	r.Header.Set("Origin", "null")
	w := httptest.NewRecorder()
	a.PublicHandler().ServeHTTP(w, r)
	return w
}

func TestHTTPOAuthConsentWithOpaqueOrigin(t *testing.T) {
	a := fixture(t)
	verifier := randomToken()
	flow := consentFlowThroughHTTP(t, a, verifier, "")
	values := url.Values{"flow": {flow}, "owner_secret": {a.Store.Secrets().Owner}, "decision": {"allow"}}
	w := opaqueConsentPost(a, values)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("opaque-origin consent: %d %s", w.Code, w.Body.String())
	}
	callback := completeConsentReturn(t, a, w)
	if callback.Query().Get("state") != "origin-regression-state" || callback.Query().Get("code") == "" {
		t.Fatal("consent did not preserve state and return a code")
	}
	if replay := opaqueConsentPost(a, values); replay.Code != http.StatusBadRequest {
		t.Fatal("consent flow replay accepted")
	}
	secrets := a.Store.Secrets()
	r := formRequest("http://"+a.Store.Config().Listen+"/oauth/token", url.Values{
		"grant_type": {"authorization_code"}, "client_id": {secrets.ClientID}, "client_secret": {secrets.ClientSecret},
		"code": {callback.Query().Get("code")}, "redirect_uri": {"https://oauth-redirect.googleusercontent.com/r/origin-regression"},
		"code_verifier": {verifier},
	})
	w = httptest.NewRecorder()
	a.PublicHandler().ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("PKCE token exchange: %d %s", w.Code, w.Body.String())
	}
	var token struct {
		Access string `json:"access_token"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &token); err != nil {
		t.Fatal(err)
	}
	w = publicRequest(a, "POST", "/mcp", token.Access, `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"name":"bash"`) {
		t.Fatalf("OAuth MCP tools/list: %d %s", w.Code, w.Body.String())
	}
}

func TestHTTPOAuthOpaqueOriginStillRequiresConsentProof(t *testing.T) {
	a := fixture(t)
	flow := consentFlowThroughHTTP(t, a, randomToken(), "")
	w := opaqueConsentPost(a, url.Values{"flow": {flow}, "owner_secret": {"wrong"}, "decision": {"allow"}})
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "access_denied") {
		t.Fatal("incorrect owner secret bypassed consent validation")
	}
	w = opaqueConsentPost(a, url.Values{"flow": {"missing"}, "owner_secret": {a.Store.Secrets().Owner}, "decision": {"allow"}})
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "invalid_request") {
		t.Fatal("missing consent flow accepted")
	}
	flow = consentFlowThroughHTTP(t, a, randomToken(), "")
	a.OAuth.mu.Lock()
	f := a.OAuth.flows[flow]
	f.Expires = time.Now().Add(-time.Second)
	a.OAuth.flows[flow] = f
	a.OAuth.mu.Unlock()
	w = opaqueConsentPost(a, url.Values{"flow": {flow}, "owner_secret": {a.Store.Secrets().Owner}, "decision": {"allow"}})
	if w.Code != http.StatusBadRequest {
		t.Fatal("expired consent flow accepted")
	}
}

func TestHTTPOAuthOriginExceptionIsScoped(t *testing.T) {
	a := fixture(t)
	for _, origin := range []string{"null", "https://gemini.google.com", "https://evil.example"} {
		for _, path := range []string{"/mcp", "/oauth/token", "/oauth/register", "/oauth/revoke", "/oauth/authorize/", "/oauth/complete"} {
			r := httptest.NewRequest("POST", "http://"+a.Store.Config().Listen+path, strings.NewReader("{}"))
			r.Header.Set("Origin", origin)
			r.Header.Set("Authorization", "Bearer "+a.Store.Secrets().Bearer)
			w := httptest.NewRecorder()
			a.PublicHandler().ServeHTTP(w, r)
			if w.Code != http.StatusForbidden {
				t.Fatalf("origin exception leaked to %s for %s: %d", path, origin, w.Code)
			}
		}
		r := httptest.NewRequest("GET", "http://"+a.Store.Config().AdminListen+"/api/credentials", nil)
		r.RemoteAddr = "127.0.0.1:12345"
		r.Header.Set("Origin", origin)
		r.Header.Set("Authorization", "Bearer "+a.Store.Secrets().Admin)
		w := httptest.NewRecorder()
		a.AdminHandler().ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Fatal("admin cross-origin protection bypassed")
		}
	}
	r := formRequest("http://"+a.Store.Config().Listen+"/oauth/authorize", url.Values{})
	r.Header.Set("Origin", "https://evil.example")
	w := httptest.NewRecorder()
	a.PublicHandler().ServeHTTP(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatal("arbitrary cross-origin consent POST allowed")
	}
}

func TestHTTPOAuthCrossSiteNavigation(t *testing.T) {
	a := fixture(t)
	for _, origin := range []string{"https://gemini.google.com", "null", "https://example.com"} {
		t.Run(origin, func(t *testing.T) {
			consentFlowThroughHTTP(t, a, randomToken(), origin)
		})
	}
}
