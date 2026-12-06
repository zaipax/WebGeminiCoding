package bridge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestHTTPExpiredOAuthChallengeHasRefreshHint(t *testing.T) {
	a := fixture(t)
	grant := issuePersistedGrant(t, a)
	a.OAuth.mu.Lock()
	entry := a.OAuth.access[digest(grant.Access)]
	entry.Expires = time.Now().Add(-time.Second)
	a.OAuth.access[digest(grant.Access)] = entry
	a.OAuth.mu.Unlock()
	w := publicRequest(a, "POST", "/mcp", grant.Access, `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)
	if w.Code != http.StatusUnauthorized || !strings.Contains(w.Header().Get("WWW-Authenticate"), `error="invalid_token"`) {
		t.Fatalf("expired OAuth request needs invalid_token challenge: status=%d challenge=%q", w.Code, w.Header().Get("WWW-Authenticate"))
	}
	w = publicRequest(a, "POST", "/mcp", "", `{}`)
	if strings.Contains(w.Header().Get("WWW-Authenticate"), `error=`) {
		t.Fatal("missing authentication should still allow ordinary discovery")
	}
	w = oauthPersistenceForm(a, "/oauth/token", url.Values{"grant_type": {"refresh_token"}, "client_id": {a.Store.Secrets().ClientID}, "client_secret": {a.Store.Secrets().ClientSecret}, "refresh_token": {grant.Refresh}}, nil)
	var next persistedGrant
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &next) != nil {
		t.Fatalf("refresh after expired challenge: %d", w.Code)
	}
	requireOAuthMCP(t, a, next.Access, http.StatusOK)
}

func diagnosticEntries(t *testing.T, a *App) []httpDiagnostic {
	t.Helper()
	data, err := json.Marshal(a.diagnostics.snapshot())
	if err != nil {
		t.Fatal(err)
	}
	var snapshot struct{ Requests []httpDiagnostic }
	if err := json.Unmarshal(data, &snapshot); err != nil {
		t.Fatal(err)
	}
	return snapshot.Requests
}

func TestHTTPDiagnosticsMetadataAndPrivacy(t *testing.T) {
	a := fixture(t)
	secrets := a.Store.Secrets()
	_ = publicRequest(a, "POST", "/mcp?token=SECRET_QUERY", "SECRET_BEARER", `SECRET_BODY`)
	_ = publicRequest(a, "GET", "/SECRET_PATH?value=SECRET_QUERY", "", "")
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"write","arguments":{"workspace":"project","path":"diagnostic.txt","content":"SECRET_FILE_CONTENT"}}}`
	w := publicRequest(a, "POST", "/mcp", secrets.Bearer, body)
	if w.Code != http.StatusOK {
		t.Fatal("instrumented tool failed", w.Code)
	}
	entries := diagnosticEntries(t, a)
	if len(entries) != 3 || entries[0].Tool != "write" || entries[0].Auth != "bearer" || len(entries[0].RPCMethods) != 1 || entries[0].RPCMethods[0] != "tools/call" || entries[0].RPCError || entries[0].ResponseBytes == 0 || entries[0].Status != 200 {
		t.Fatalf("missing SDK/HTTP correlation: %+v", entries)
	}
	if entries[1].Path != "(other)" || entries[2].Auth != "unknown_token" || entries[2].ErrorCode != "invalid_token" || entries[2].Status != 401 {
		t.Fatal("missing safe rejection metadata", entries)
	}
	for _, token := range []string{"", secrets.Bearer} {
		if w := adminRequest(a, "GET", "/api/diagnostics", token, ""); w.Code != 401 {
			t.Fatal("diagnostics accepts non-admin credentials", w.Code)
		}
	}
	w = adminRequest(a, "GET", "/api/diagnostics", secrets.Admin, "")
	if w.Code != 200 {
		t.Fatal("private diagnostics unavailable", w.Code)
	}
	for _, private := range []string{secrets.Admin, secrets.Owner, secrets.Bearer, secrets.ClientSecret, "SECRET_QUERY", "SECRET_BEARER", "SECRET_BODY", "SECRET_PATH", "SECRET_FILE_CONTENT", "diagnostic.txt"} {
		if strings.Contains(w.Body.String(), private) {
			t.Fatal("diagnostics leaked request or secret data")
		}
	}
	if publicRequest(a, "GET", "/api/diagnostics", secrets.Bearer, "").Code != 404 {
		t.Fatal("diagnostics exposed on public listener")
	}
}

func TestHTTPDiagnosticsOAuthGrantSummary(t *testing.T) {
	a := fixture(t)
	grant := issuePersistedGrant(t, a)
	secret := a.Store.Secrets()
	w := oauthPersistenceForm(a, "/oauth/token", url.Values{"grant_type": {"refresh_token"}, "client_id": {secret.ClientID}, "client_secret": {secret.ClientSecret}, "refresh_token": {grant.Refresh}}, nil)
	if w.Code != 200 {
		t.Fatal("instrumented token refresh failed", w.Code)
	}
	entries := diagnosticEntries(t, a)
	if len(entries) == 0 || entries[0].Grant != "refresh_token" || entries[0].Path != "/oauth/token" || entries[0].Status != 200 || entries[0].Auth != "client_post" {
		t.Fatalf("missing safe grant metadata: %+v", entries)
	}
	data := adminRequest(a, "GET", "/api/diagnostics", secret.Admin, "")
	for _, private := range []string{grant.Access, grant.Refresh, secret.ClientSecret, secret.ClientID} {
		if strings.Contains(data.Body.String(), private) {
			t.Fatal("OAuth diagnostics leaked a credential or client ID")
		}
	}
	if a.OAuth.diagnosticSummary()["active_refresh"] != 1 || a.OAuth.diagnosticSummary()["active_access"] != 2 {
		t.Fatal("incorrect aggregate OAuth state")
	}
}

func TestHTTPDiagnosticsActiveRequestAndToolError(t *testing.T) {
	a := fixture(t)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- publicRequest(a, "POST", "/mcp", a.Store.Secrets().Bearer, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"bash","arguments":{"workspace":"project","command":"printf SECRET_COMMAND"}}}`)
	}()
	deadline := time.Now().Add(3 * time.Second)
	for len(a.Approvals.List()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	pending := a.Approvals.List()
	if len(pending) != 1 {
		t.Fatal("pending test request missing")
	}
	entries := diagnosticEntries(t, a)
	if len(entries) != 1 || !entries[0].Active || entries[0].Tool != "bash" || entries[0].Status != 0 {
		t.Fatalf("active request not visible: %+v", entries)
	}
	state := adminRequest(a, "GET", "/api/diagnostics", a.Store.Secrets().Admin, "")
	if strings.Contains(state.Body.String(), "SECRET_COMMAND") || !strings.Contains(state.Body.String(), `"pending_approvals":1`) {
		t.Fatal("pending command leaked or count missing")
	}
	a.Approvals.Decide(pending[0].ID, false)
	select {
	case w := <-done:
		if w.Code != 200 {
			t.Fatal("instrumented MCP application error used incorrect HTTP status", w.Code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("instrumented request did not complete")
	}
	entries = diagnosticEntries(t, a)
	if entries[0].Active || !entries[0].RPCError || entries[0].Status != 200 {
		t.Fatal("completed application error misclassified", entries)
	}
}

func TestHTTPDiagnosticsBoundAndStreaming(t *testing.T) {
	a := fixture(t)
	for i := 0; i < maxDiagnosticHistory+5; i++ {
		_ = publicRequest(a, "POST", "/mcp", "", "")
	}
	entries := diagnosticEntries(t, a)
	if len(entries) != maxDiagnosticHistory || entries[len(entries)-1].ID != 6 {
		t.Fatal("diagnostic history is not bounded")
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest("POST", "http://localhost/mcp", nil)
	a.tracePublic(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte("stream data"))
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Fatal("ResponseController streaming broken", err)
		}
	})).ServeHTTP(w, r)
	entries = diagnosticEntries(t, a)
	if !w.Flushed || entries[0].Status != http.StatusAccepted || entries[0].ResponseBytes != int64(len("stream data")) {
		t.Fatal("streaming response changed by instrumentation")
	}
}

func TestHTTPDiagnosticsCancelledRequest(t *testing.T) {
	a := fixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := httptest.NewRequest("POST", "http://localhost/mcp", nil).WithContext(ctx)
	a.tracePublic(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})).ServeHTTP(httptest.NewRecorder(), r)
	entries := diagnosticEntries(t, a)
	if len(entries) != 1 || !entries[0].Cancelled || entries[0].Active || entries[0].Status != 0 {
		t.Fatal("cancellation was reported as a successful response", entries)
	}
}

func TestHTTPDiagnosticsPreservesDefaultResponseContentType(t *testing.T) {
	a := fixture(t)
	w := httptest.NewRecorder()
	a.tracePublic(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("<!doctype html><title>ok</title>"))
	})).ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/page", nil))
	if !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
		t.Fatal("observer suppressed HTTP content-type detection")
	}
}
