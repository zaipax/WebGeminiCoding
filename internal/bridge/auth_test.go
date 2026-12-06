package bridge

import (
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

func formRequest(path string, v url.Values) *http.Request {
	r := httptest.NewRequest("POST", path, strings.NewReader(v.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return r
}
func authCode(t *testing.T, a *App, verifier string) string {
	t.Helper()
	s := a.Store.Secrets()
	q := url.Values{"client_id": {s.ClientID}, "redirect_uri": {"https://oauth-redirect.googleusercontent.com/r/test-app"}, "response_type": {"code"}, "code_challenge": {digest(verifier)}, "code_challenge_method": {"S256"}, "state": {"csrf-state"}, "resource": {a.Store.Config().PublicURL + "/mcp"}, "scope": {"mcp"}}
	w := httptest.NewRecorder()
	a.OAuth.Authorize(w, httptest.NewRequest("GET", "/oauth/authorize?"+q.Encode(), nil))
	if w.Code != 200 {
		t.Fatalf("authorize %d %s", w.Code, w.Body.String())
	}
	flow := regexp.MustCompile(`name="flow" value="([^"]+)"`).FindStringSubmatch(w.Body.String())
	if len(flow) != 2 {
		t.Fatal("missing consent flow")
	}
	w = httptest.NewRecorder()
	a.OAuth.Authorize(w, formRequest("/oauth/authorize", url.Values{"flow": {flow[1]}, "owner_secret": {s.Owner}, "decision": {"allow"}}))
	if w.Code != 303 {
		t.Fatalf("consent %d %s", w.Code, w.Body.String())
	}
	u := completeConsentReturn(t, a, w)
	if u.Query().Get("state") != "csrf-state" {
		t.Fatal("state not preserved")
	}
	return u.Query().Get("code")
}

func completeConsentReturn(t *testing.T, a *App, redirect *httptest.ResponseRecorder) *url.URL {
	t.Helper()
	location, err := url.Parse(redirect.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	if location.Host != "" || location.Path != "/oauth/complete" || location.Query().Get("ticket") == "" {
		t.Fatal("consent must redirect to a same-origin return page")
	}
	r := httptest.NewRequest("GET", "http://"+a.Store.Config().Listen+location.String(), nil)
	r.Header.Set("Origin", "null")
	w := httptest.NewRecorder()
	a.PublicHandler().ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("return page: %d %s", w.Code, w.Body.String())
	}
	link := regexp.MustCompile(`<a id="continue-link" href="([^"]+)"`).FindStringSubmatch(w.Body.String())
	if len(link) != 2 {
		t.Fatal("return page must have a manual fallback link")
	}
	u, err := url.Parse(html.UnescapeString(link[1]))
	if err != nil {
		t.Fatal(err)
	}
	return u
}
func tokenRequest(a *App, grant, code, verifier string) *httptest.ResponseRecorder {
	s := a.Store.Secrets()
	v := url.Values{"grant_type": {grant}, "client_id": {s.ClientID}, "client_secret": {s.ClientSecret}, "redirect_uri": {"https://oauth-redirect.googleusercontent.com/r/test-app"}, "code_verifier": {verifier}}
	if grant == "refresh_token" {
		v.Set("refresh_token", code)
	} else {
		v.Set("code", code)
	}
	w := httptest.NewRecorder()
	a.OAuth.Token(w, formRequest("/oauth/token", v))
	return w
}
func TestOAuthPKCERefreshRevocation(t *testing.T) {
	a := fixture(t)
	v := randomToken()
	code := authCode(t, a, v)
	w := tokenRequest(a, "authorization_code", code, v)
	if w.Code != 200 {
		t.Fatalf("token %d %s", w.Code, w.Body.String())
	}
	var first map[string]any
	if e := json.Unmarshal(w.Body.Bytes(), &first); e != nil {
		t.Fatal(e)
	}
	access := first["access_token"].(string)
	refresh := first["refresh_token"].(string)
	if !a.OAuth.Valid(access) {
		t.Fatal("access token invalid")
	}
	if w = tokenRequest(a, "authorization_code", code, v); w.Code == 200 {
		t.Fatal("authorization code replay accepted")
	}
	w = tokenRequest(a, "refresh_token", refresh, "")
	if w.Code != 200 {
		t.Fatalf("refresh %d %s", w.Code, w.Body.String())
	}
	if !a.OAuth.Valid(access) {
		t.Fatal("refresh interrupted a still-valid access token")
	}
	var next map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &next)
	if !a.OAuth.Valid(next["access_token"].(string)) {
		t.Fatal("new access invalid")
	}
	if next["refresh_token"] != refresh {
		t.Fatal("confidential client refresh credential changed")
	}
	if w = tokenRequest(a, "refresh_token", refresh, ""); w.Code != 200 {
		t.Fatal("persistent linking refresh could not be reused")
	}
	s := a.Store.Secrets()
	w = httptest.NewRecorder()
	a.OAuth.Revoke(w, formRequest("/oauth/revoke", url.Values{"client_id": {s.ClientID}, "client_secret": {s.ClientSecret}, "token": {next["refresh_token"].(string)}}))
	if w.Code != 200 || a.OAuth.Valid(next["access_token"].(string)) || a.OAuth.Valid(access) {
		t.Fatal("revocation failed")
	}
	if !a.OAuth.Valid(s.Bearer) || a.OAuth.Valid("") {
		t.Fatal("static bearer validation failed")
	}
}
func TestOAuthRejectsInvalidProofAndExpiry(t *testing.T) {
	a := fixture(t)
	v := randomToken()
	code := authCode(t, a, v)
	if w := tokenRequest(a, "authorization_code", code, randomToken()); w.Code == 200 {
		t.Fatal("wrong PKCE accepted")
	}
	code = authCode(t, a, v)
	a.OAuth.mu.Lock()
	f := a.OAuth.codes[digest(code)]
	f.Expires = time.Now().Add(-time.Second)
	a.OAuth.codes[digest(code)] = f
	a.OAuth.mu.Unlock()
	if w := tokenRequest(a, "authorization_code", code, v); w.Code == 200 {
		t.Fatal("expired code accepted")
	}
	if a.OAuth.allowedRedirect("https://oauth-redirect.googleusercontent.com.evil/r/test") || a.OAuth.allowedRedirect("https://oauth-redirect.googleusercontent.com/r/test#evil") || a.OAuth.allowedRedirect("http://oauth-redirect.googleusercontent.com/r/test") {
		t.Fatal("unsafe redirect allowed")
	}
	if w := tokenRequest(a, "client_credentials", "", ""); w.Code != 400 {
		t.Fatal("unsupported grant accepted")
	}
}
func TestOAuthDynamicClientAndMetadata(t *testing.T) {
	a := fixture(t)
	for _, path := range []string{"/.well-known/oauth-authorization-server", "/.well-known/oauth-protected-resource/mcp"} {
		w := httptest.NewRecorder()
		a.OAuth.Metadata(w, httptest.NewRequest("GET", path, nil))
		if w.Code != 200 || !strings.Contains(w.Body.String(), "https://test.example.com") {
			t.Fatal("invalid metadata")
		}
	}
	register := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		a.OAuth.Register(w, httptest.NewRequest("POST", "/oauth/register", strings.NewReader(body)))
		return w
	}
	if w := register(`{"redirect_uris":["https://evil.example.com/callback"]}`); w.Code != 400 {
		t.Fatal("untrusted DCR redirect accepted")
	}
	w := register(`{"redirect_uris":["https://oauth-redirect.googleusercontent.com/r/test"],"token_endpoint_auth_method":"none"}`)
	if w.Code != 201 {
		t.Fatalf("DCR %d %s", w.Code, w.Body.String())
	}
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	c, ok := a.OAuth.client(out["client_id"].(string))
	if !ok || c.Method != "none" {
		t.Fatal("dynamic client unavailable")
	}
	q := url.Values{"client_id": {c.ID}, "redirect_uri": {"https://oauth-redirect.googleusercontent.com/r/other"}, "response_type": {"code"}, "code_challenge": {digest(randomToken())}, "code_challenge_method": {"S256"}}
	w = httptest.NewRecorder()
	a.OAuth.Authorize(w, httptest.NewRequest("GET", "/oauth/authorize?"+q.Encode(), nil))
	if w.Code != 400 {
		t.Fatal("DCR client redirected to unregistered callback")
	}
	for i := 0; i < 130; i++ {
		w = httptest.NewRecorder()
		a.OAuth.rate(w)
	}
	if w.Code != 429 {
		t.Fatal("rate limit not enforced")
	}
}

func TestOAuthReturnTicketSafety(t *testing.T) {
	a := fixture(t)
	f := authFlow{Redirect: "https://oauth-redirect.googleusercontent.com/r/return-test", State: "value & quotation \" and unicode 中文"}
	w := httptest.NewRecorder()
	a.OAuth.redirect(w, httptest.NewRequest("POST", "/oauth/authorize", nil), f, "error", "access_denied")
	returnURL := w.Header().Get("Location")
	callback := completeConsentReturn(t, a, w)
	if callback.Query().Get("state") != f.State || callback.Query().Get("error") != "access_denied" {
		t.Fatal("return page corrupted callback values")
	}
	if retry := publicRequest(a, "GET", returnURL, "", ""); retry.Code != http.StatusBadRequest {
		t.Fatal("return ticket replay accepted")
	}
	if forged := publicRequest(a, "GET", "/oauth/complete?target=https://evil.example/", "", ""); forged.Code != http.StatusBadRequest {
		t.Fatal("untrusted return URL accepted")
	}
	w = httptest.NewRecorder()
	a.OAuth.redirect(w, httptest.NewRequest("POST", "/oauth/authorize", nil), f, "error", "access_denied")
	u, _ := url.Parse(w.Header().Get("Location"))
	key := digest(u.Query().Get("ticket"))
	a.OAuth.mu.Lock()
	pending := a.OAuth.returns[key]
	pending.Expires = time.Now().Add(-time.Second)
	a.OAuth.returns[key] = pending
	a.OAuth.mu.Unlock()
	if expired := publicRequest(a, "GET", u.String(), "", ""); expired.Code != http.StatusBadRequest {
		t.Fatal("expired return ticket accepted")
	}
	w = httptest.NewRecorder()
	a.OAuth.redirect(w, httptest.NewRequest("POST", "/oauth/authorize", nil), f, "error", "access_denied")
	a.OAuth.RevokeAll()
	if revoked := publicRequest(a, "GET", w.Header().Get("Location"), "", ""); revoked.Code != http.StatusBadRequest {
		t.Fatal("revoked return ticket accepted")
	}
}
