package bridge

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

type persistedGrant struct {
	Access  string `json:"access_token"`
	Refresh string `json:"refresh_token"`
}

func issuePersistedGrant(t *testing.T, a *App) persistedGrant {
	t.Helper()
	verifier := randomToken()
	w := tokenRequest(a, "authorization_code", authCode(t, a, verifier), verifier)
	var grant persistedGrant
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &grant) != nil || grant.Access == "" || grant.Refresh == "" {
		t.Fatalf("issue grant: status=%d", w.Code)
	}
	return grant
}

func restartOAuthApp(t *testing.T, a *App) *App {
	t.Helper()
	s, err := OpenStore(a.Store.Dir)
	if err != nil {
		t.Fatal(err)
	}
	return NewApp(s)
}

func requireOAuthMCP(t *testing.T, a *App, access string, status int) {
	t.Helper()
	w := publicRequest(a, "POST", "/mcp", access, `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)
	if w.Code != status {
		t.Fatalf("MCP after lifecycle change: want=%d got=%d", status, w.Code)
	}
}

func TestOAuthPersistenceRestartKeepsAccessAndRefresh(t *testing.T) {
	a := fixture(t)
	first := issuePersistedGrant(t, a)
	requireOAuthMCP(t, a, first.Access, http.StatusOK)
	a = restartOAuthApp(t, a)
	requireOAuthMCP(t, a, first.Access, http.StatusOK)
	w := tokenRequest(a, "refresh_token", first.Refresh, "")
	if w.Code != http.StatusOK {
		t.Fatalf("refresh after restart: want=200 got=%d", w.Code)
	}
	var next persistedGrant
	if err := json.Unmarshal(w.Body.Bytes(), &next); err != nil {
		t.Fatal(err)
	}
	a = restartOAuthApp(t, a)
	requireOAuthMCP(t, a, next.Access, http.StatusOK)
	requireOAuthMCP(t, a, first.Access, http.StatusOK)
	if next.Refresh != first.Refresh {
		t.Fatal("persistent linking changed the original refresh credential")
	}
	if w = tokenRequest(a, "refresh_token", first.Refresh, ""); w.Code != http.StatusOK {
		t.Fatalf("persistent refresh did not survive second restart: %d", w.Code)
	}
	s := a.Store.Secrets()
	w = oauthPersistenceForm(a, "/oauth/revoke", url.Values{"client_id": {s.ClientID}, "client_secret": {s.ClientSecret}, "token": {next.Refresh}}, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("revoke: %d", w.Code)
	}
	a = restartOAuthApp(t, a)
	requireOAuthMCP(t, a, first.Access, http.StatusUnauthorized)
	requireOAuthMCP(t, a, next.Access, http.StatusUnauthorized)
	if tokenRequest(a, "refresh_token", next.Refresh, "").Code != http.StatusBadRequest {
		t.Fatal("revoked refresh token revived after restart")
	}
}

func oauthPersistenceForm(a *App, path string, values url.Values, client *oauthClient) *httptest.ResponseRecorder {
	r := formRequest(path, values)
	r.Host = a.Store.Config().Listen
	if client != nil && client.Method == "client_secret_basic" {
		r.SetBasicAuth(url.QueryEscape(client.ID), url.QueryEscape(client.Secret))
	}
	w := httptest.NewRecorder()
	a.PublicHandler().ServeHTTP(w, r)
	return w
}

func TestOAuthPersistenceDynamicClientSurvivesRestart(t *testing.T) {
	for _, method := range []string{"none", "client_secret_post", "client_secret_basic"} {
		t.Run(method, func(t *testing.T) {
			a := fixture(t)
			body, _ := json.Marshal(map[string]any{"redirect_uris": []string{"https://oauth-redirect.googleusercontent.com/r/test-app"}, "token_endpoint_auth_method": method})
			w := publicRequest(a, "POST", "/oauth/register", "", string(body))
			var registered struct {
				ID     string `json:"client_id"`
				Secret string `json:"client_secret"`
			}
			if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &registered) != nil {
				t.Fatalf("register: %d", w.Code)
			}
			a = restartOAuthApp(t, a)
			client, ok := a.OAuth.client(registered.ID)
			if !ok || client.Secret != registered.Secret || client.Method != method {
				t.Fatal("dynamic client did not survive restart")
			}
			verifier := randomToken()
			q := url.Values{"client_id": {client.ID}, "redirect_uri": {client.Redirects[0]}, "response_type": {"code"}, "code_challenge": {digest(verifier)}, "code_challenge_method": {"S256"}, "resource": {a.Store.Config().PublicURL + "/mcp"}}
			w = publicRequest(a, "GET", "/oauth/authorize?"+q.Encode(), "", "")
			flow := regexp.MustCompile(`name="flow" value="([^"]+)"`).FindStringSubmatch(w.Body.String())
			if w.Code != http.StatusOK || len(flow) != 2 {
				t.Fatalf("dynamic authorize: %d", w.Code)
			}
			w = oauthPersistenceForm(a, "/oauth/authorize", url.Values{"flow": {flow[1]}, "owner_secret": {a.Store.Secrets().Owner}, "decision": {"allow"}}, nil)
			if w.Code != http.StatusSeeOther {
				t.Fatalf("consent: %d", w.Code)
			}
			callback := completeConsentReturn(t, a, w)
			values := url.Values{"grant_type": {"authorization_code"}, "code": {callback.Query().Get("code")}, "redirect_uri": {client.Redirects[0]}, "code_verifier": {verifier}}
			if method != "client_secret_basic" {
				values.Set("client_id", client.ID)
				if method != "none" {
					values.Set("client_secret", client.Secret)
				}
			}
			w = oauthPersistenceForm(a, "/oauth/token", values, &client)
			var grant persistedGrant
			if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &grant) != nil {
				t.Fatalf("dynamic token: %d", w.Code)
			}
			a = restartOAuthApp(t, a)
			requireOAuthMCP(t, a, grant.Access, http.StatusOK)
			values.Set("grant_type", "refresh_token")
			values.Set("refresh_token", grant.Refresh)
			if w = oauthPersistenceForm(a, "/oauth/token", values, &client); w.Code != http.StatusOK {
				t.Fatalf("dynamic refresh after restart: %d", w.Code)
			}
			var renewed persistedGrant
			if err := json.Unmarshal(w.Body.Bytes(), &renewed); err != nil {
				t.Fatal(err)
			}
			if method == "none" {
				if renewed.Refresh == grant.Refresh {
					t.Fatal("public client did not rotate its refresh credential")
				}
				if replay := oauthPersistenceForm(a, "/oauth/token", values, &client); replay.Code != http.StatusBadRequest {
					t.Fatal("public client refresh replay accepted", replay.Code)
				}
			} else if renewed.Refresh != grant.Refresh {
				t.Fatal("confidential dynamic client did not preserve its refresh credential")
			}
			b, err := os.ReadFile(filepath.Join(a.Store.Dir, oauthStateFileName))
			if err != nil || strings.Contains(string(b), client.ID) || (client.Secret != "" && strings.Contains(string(b), client.Secret)) || strings.Contains(string(b), grant.Access) || strings.Contains(string(b), grant.Refresh) {
				t.Fatal("OAuth state is not encrypted", err)
			}
		})
	}
}

func TestOAuthPersistenceExpiryAndReadOnlyLoad(t *testing.T) {
	a := fixture(t)
	path := filepath.Join(a.Store.Dir, oauthStateFileName)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("constructor wrote OAuth state")
	}
	grant := issuePersistedGrant(t, a)
	a.OAuth.mu.Lock()
	for key, token := range a.OAuth.access {
		token.Expires = time.Now().Add(-time.Second)
		a.OAuth.access[key] = token
	}
	if err := a.OAuth.persistStateLocked(); err != nil {
		t.Fatal(err)
	}
	a.OAuth.mu.Unlock()
	before, _ := os.ReadFile(path)
	a = restartOAuthApp(t, a)
	after, _ := os.ReadFile(path)
	if string(before) != string(after) {
		t.Fatal("loading rewrote OAuth state")
	}
	if runtime.GOOS != "windows" {
		st, _ := os.Stat(path)
		if st.Mode().Perm()&0077 != 0 {
			t.Fatal("OAuth state permissions are too broad")
		}
	}
	requireOAuthMCP(t, a, grant.Access, http.StatusUnauthorized)
	if w := tokenRequest(a, "refresh_token", grant.Refresh, ""); w.Code != http.StatusOK {
		t.Fatalf("unexpired refresh did not survive expired access: %d", w.Code)
	}
	a.OAuth.mu.Lock()
	for key, token := range a.OAuth.refresh {
		token.Expires = time.Now().Add(-time.Second)
		a.OAuth.refresh[key] = token
	}
	if err := a.OAuth.persistStateLocked(); err != nil {
		t.Fatal(err)
	}
	a.OAuth.mu.Unlock()
	a = restartOAuthApp(t, a)
	if len(a.OAuth.refresh) != 0 {
		t.Fatal("expired refresh tokens restored")
	}
}

func blockOAuthSnapshot(t *testing.T, a *App) func() {
	t.Helper()
	return blockOAuthFile(t, filepath.Join(a.Store.Dir, oauthStateFileName))
}

func blockOAuthFile(t *testing.T, path string) func() {
	t.Helper()
	backup := path + ".test-backup"
	if err := os.Rename(path, backup); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(backup, path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestOAuthPersistenceRegistrationAndRevocationWriteFailures(t *testing.T) {
	a := fixture(t)
	path := filepath.Join(a.Store.Dir, oauthStateFileName)
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	body := `{"redirect_uris":["https://oauth-redirect.googleusercontent.com/r/test-app"],"token_endpoint_auth_method":"client_secret_post"}`
	w := publicRequest(a, "POST", "/oauth/register", "", body)
	if w.Code != http.StatusServiceUnavailable || len(a.OAuth.clients) != 0 {
		t.Fatal("registration acknowledged an unsaved client", w.Code)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	grant := issuePersistedGrant(t, a)
	restore := blockOAuthSnapshot(t, a)
	s := a.Store.Secrets()
	values := url.Values{"client_id": {s.ClientID}, "client_secret": {s.ClientSecret}, "token": {grant.Refresh}}
	w = oauthPersistenceForm(a, "/oauth/revoke", values, nil)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatal("revocation claimed success without saving", w.Code)
	}
	restore()
	a = restartOAuthApp(t, a)
	requireOAuthMCP(t, a, grant.Access, http.StatusOK)
	if w = oauthPersistenceForm(a, "/oauth/revoke", values, nil); w.Code != http.StatusOK {
		t.Fatal("revocation could not be retried", w.Code)
	}
	a = restartOAuthApp(t, a)
	requireOAuthMCP(t, a, grant.Access, http.StatusUnauthorized)
}

func TestOAuthPersistenceRevocationGenerationFailure(t *testing.T) {
	a := fixture(t)
	grant := issuePersistedGrant(t, a)
	restore := blockOAuthFile(t, filepath.Join(a.Store.Dir, "secrets.json"))
	if err := a.OAuth.RevokeAll(); err == nil {
		t.Fatal("full revocation acknowledged an unsaved generation")
	}
	restore()
	a = restartOAuthApp(t, a)
	requireOAuthMCP(t, a, grant.Access, http.StatusOK)
	if err := a.OAuth.RevokeAll(); err != nil {
		t.Fatal(err)
	}
	a = restartOAuthApp(t, a)
	requireOAuthMCP(t, a, grant.Access, http.StatusUnauthorized)
}

// Subprocess helper uses synthetic private data and never connects to Google.
func TestOAuthPersistenceProcessHelper(t *testing.T) {
	if os.Getenv("WEBGEMINI_OAUTH_TEST_HELPER") != "1" {
		t.Skip("subprocess helper")
	}
	s, err := OpenStore(os.Getenv("WEBGEMINI_OAUTH_TEST_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	if err := NewApp(s).Run(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestOAuthPersistenceProcessRestart(t *testing.T) {
	a := fixture(t)
	unusedAddress := func() string {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		address := listener.Addr().String()
		_ = listener.Close()
		return address
	}
	cfg := a.Store.Config()
	cfg.Listen = unusedAddress()
	for cfg.AdminListen = unusedAddress(); cfg.AdminListen == cfg.Listen; cfg.AdminListen = unusedAddress() {
	}
	a.Store.mu.Lock()
	a.Store.cfg = cfg
	a.Store.mu.Unlock()
	if err := saveJSON(filepath.Join(a.Store.Dir, "config.json"), cfg); err != nil {
		t.Fatal(err)
	}
	first := issuePersistedGrant(t, a)
	client := &http.Client{Timeout: 2 * time.Second}
	base := "http://" + cfg.Listen
	start := func() func() {
		executable, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(context.Background(), executable, "-test.run=^TestOAuthPersistenceProcessHelper$", "-test.timeout=30s")
		cmd.Env = append(os.Environ(), "WEBGEMINI_OAUTH_TEST_HELPER=1", "WEBGEMINI_OAUTH_TEST_DIR="+a.Store.Dir)
		var logs bytes.Buffer
		cmd.Stdout, cmd.Stderr = &logs, &logs
		kill, err := startProcess(cmd)
		if err != nil {
			t.Fatal(err)
		}
		var once sync.Once
		stop := func() { once.Do(func() { kill(); _ = cmd.Wait() }) }
		t.Cleanup(stop)
		deadline := time.Now().Add(10 * time.Second)
		for time.Now().Before(deadline) {
			response, err := client.Get(base + "/healthz")
			if err == nil {
				_ = response.Body.Close()
				if response.StatusCode == http.StatusOK {
					return stop
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
		stop()
		t.Fatalf("test subprocess did not become ready: %s", logs.String())
		return nil
	}
	request := func(path, token string, values url.Values) (int, persistedGrant) {
		body := `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`
		contentType := "application/json"
		if values != nil {
			body, contentType = values.Encode(), "application/x-www-form-urlencoded"
		}
		r, err := http.NewRequest("POST", base+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Content-Type", contentType)
		r.Header.Set("Accept", "application/json, text/event-stream")
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		response, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		b, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		var grant persistedGrant
		_ = json.Unmarshal(b, &grant)
		return response.StatusCode, grant
	}
	s := a.Store.Secrets()
	values := url.Values{"client_id": {s.ClientID}, "client_secret": {s.ClientSecret}, "grant_type": {"refresh_token"}, "refresh_token": {first.Refresh}}
	stop := start()
	if status, _ := request("/mcp", first.Access, nil); status != http.StatusOK {
		t.Fatalf("original credential in subprocess: %d", status)
	}
	status, next := request("/oauth/token", "", values)
	if status != http.StatusOK || next.Access == "" {
		t.Fatalf("subprocess refresh: %d", status)
	}
	stop() // Forced process termination, without a graceful flush.
	stop = start()
	if status, _ = request("/mcp", next.Access, nil); status != http.StatusOK {
		t.Fatalf("credential after actual process restart: %d", status)
	}
	if next.Refresh != first.Refresh {
		t.Fatal("confidential refresh changed in subprocess")
	}
	if status, _ = request("/oauth/token", "", values); status != http.StatusOK {
		t.Fatal("persistent refresh not usable after process restart", status)
	}
	values.Set("token", next.Refresh)
	if status, _ = request("/oauth/revoke", "", values); status != http.StatusOK {
		t.Fatal("subprocess revoke", status)
	}
	stop()
	stop = start()
	defer stop()
	if status, _ = request("/mcp", next.Access, nil); status != http.StatusUnauthorized {
		t.Fatal("revocation did not survive actual process restart", status)
	}
}

func TestOAuthPersistenceWriteFailureRetry(t *testing.T) {
	a := fixture(t)
	verifier := randomToken()
	code := authCode(t, a, verifier)
	path := filepath.Join(a.Store.Dir, oauthStateFileName)
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if w := tokenRequest(a, "authorization_code", code, verifier); w.Code != http.StatusServiceUnavailable || a.OAuth.StorageError() == "" {
		t.Fatalf("failed save issued credentials: %d", w.Code)
	}
	if len(a.OAuth.access) != 0 || len(a.OAuth.refresh) != 0 {
		t.Fatal("failed save left unpersisted credentials in memory")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	w := tokenRequest(a, "authorization_code", code, verifier)
	var grant persistedGrant
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &grant) != nil || a.OAuth.StorageError() != "" {
		t.Fatalf("could not retry code after save recovered: %d", w.Code)
	}
	restore := blockOAuthSnapshot(t, a)
	if w = tokenRequest(a, "refresh_token", grant.Refresh, ""); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("failed refresh save: %d", w.Code)
	}
	requireOAuthMCP(t, a, grant.Access, http.StatusOK)
	restore()
	a = restartOAuthApp(t, a)
	if w = tokenRequest(a, "refresh_token", grant.Refresh, ""); w.Code != http.StatusOK {
		t.Fatalf("failed save consumed refresh credential: %d", w.Code)
	}
}

func TestOAuthPersistenceRevokeAllCannotReviveOldSnapshot(t *testing.T) {
	a := fixture(t)
	grant := issuePersistedGrant(t, a)
	restore := blockOAuthSnapshot(t, a)
	if err := a.OAuth.RevokeAll(); err == nil {
		t.Fatal("expected snapshot write failure")
	}
	requireOAuthMCP(t, a, grant.Access, http.StatusUnauthorized)
	restore()
	a = restartOAuthApp(t, a)
	requireOAuthMCP(t, a, grant.Access, http.StatusUnauthorized)
	if w := tokenRequest(a, "refresh_token", grant.Refresh, ""); w.Code != http.StatusBadRequest {
		t.Fatalf("revoked session revived from old snapshot: %d", w.Code)
	}
}

func TestOAuthPersistenceCorruptionFailsClosed(t *testing.T) {
	for _, kind := range []string{"malformed", "version", "tampered", "oversized"} {
		t.Run(kind, func(t *testing.T) {
			a := fixture(t)
			grant := issuePersistedGrant(t, a)
			path := filepath.Join(a.Store.Dir, oauthStateFileName)
			b, _ := os.ReadFile(path)
			switch kind {
			case "malformed":
				b = []byte("not json")
			case "oversized":
				b = []byte(strings.Repeat("x", maxOAuthStateBytes+1))
			default:
				var envelope oauthEnvelope
				_ = json.Unmarshal(b, &envelope)
				if kind == "version" {
					envelope.Version = 99
				} else {
					envelope.Ciphertext[0] ^= 1
				}
				b, _ = json.Marshal(envelope)
			}
			if err := os.WriteFile(path, b, 0600); err != nil {
				t.Fatal(err)
			}
			a = restartOAuthApp(t, a)
			if a.OAuth.StorageError() == "" {
				t.Fatal("corruption was hidden")
			}
			requireOAuthMCP(t, a, grant.Access, http.StatusUnauthorized)
			requireOAuthMCP(t, a, a.Store.Secrets().Bearer, http.StatusOK)
			if w := tokenRequest(a, "refresh_token", grant.Refresh, ""); w.Code != http.StatusServiceUnavailable {
				t.Fatalf("corrupt state accepted a grant: %d", w.Code)
			}
			state := adminRequest(a, "GET", "/api/state", a.Store.Secrets().Admin, "")
			if !strings.Contains(state.Body.String(), `"oauth_storage_error":"`) || strings.Contains(state.Body.String(), grant.Access) || strings.Contains(state.Body.String(), grant.Refresh) {
				t.Fatal("private state lacks safe storage status")
			}
			after, _ := os.ReadFile(path)
			if string(b) != string(after) {
				t.Fatal("corrupt original was overwritten")
			}
			if err := a.OAuth.RevokeAll(); err != nil {
				t.Fatal("explicit owner reset could not recover state", err)
			}
			if a.OAuth.StorageError() != "" {
				t.Fatal("reset did not clear storage error")
			}
		})
	}
}

func TestOAuthPersistenceConcurrentRefresh(t *testing.T) {
	a := fixture(t)
	grant := issuePersistedGrant(t, a)
	responses := make(chan *httptest.ResponseRecorder, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); responses <- tokenRequest(a, "refresh_token", grant.Refresh, "") }()
	}
	wg.Wait()
	close(responses)
	success, rejected := 0, 0
	var next persistedGrant
	for w := range responses {
		if w.Code == http.StatusOK {
			success++
			_ = json.Unmarshal(w.Body.Bytes(), &next)
			if next.Refresh != grant.Refresh {
				t.Fatal("concurrent confidential refresh changed the credential")
			}
		} else if w.Code == http.StatusBadRequest {
			rejected++
		}
	}
	if success != 2 || rejected != 0 {
		t.Fatal("concurrent persistent linking refresh was rejected", success, rejected)
	}
	a = restartOAuthApp(t, a)
	requireOAuthMCP(t, a, next.Access, http.StatusOK)
	requireOAuthMCP(t, a, grant.Access, http.StatusOK)
}

func TestOAuthPersistenceOwnerChangesRevoke(t *testing.T) {
	for _, change := range []string{"public_url", "rotate"} {
		t.Run(change, func(t *testing.T) {
			a := fixture(t)
			grant := issuePersistedGrant(t, a)
			admin := a.Store.Secrets().Admin
			var w *httptest.ResponseRecorder
			if change == "public_url" {
				cfg := a.Store.Config()
				cfg.PublicURL = "https://changed.example.com"
				body, _ := json.Marshal(cfg)
				w = adminRequest(a, "PUT", "/api/config", admin, string(body))
			} else {
				w = adminRequest(a, "POST", "/api/rotate", admin, "")
			}
			if w.Code != http.StatusOK {
				t.Fatalf("owner update: %d", w.Code)
			}
			a = restartOAuthApp(t, a)
			requireOAuthMCP(t, a, grant.Access, http.StatusUnauthorized)
			if tokenRequest(a, "refresh_token", grant.Refresh, "").Code != http.StatusBadRequest {
				t.Fatal("owner change did not revoke persisted grant")
			}
		})
	}
}

func TestOAuthPersistenceWorkspaceChangesKeepSession(t *testing.T) {
	a := fixture(t)
	grant := issuePersistedGrant(t, a)
	cfg := a.Store.Config()
	cfg.Workspaces[0].Bash = BashDisabled
	cfg.Workspaces[0].Write = false
	body, _ := json.Marshal(cfg)
	if w := adminRequest(a, "PUT", "/api/config", a.Store.Secrets().Admin, string(body)); w.Code != http.StatusOK {
		t.Fatalf("workspace update: %d", w.Code)
	}
	a = restartOAuthApp(t, a)
	requireOAuthMCP(t, a, grant.Access, http.StatusOK)
	if w := tokenRequest(a, "refresh_token", grant.Refresh, ""); w.Code != http.StatusOK {
		t.Fatalf("workspace-only update revoked authorization: %d", w.Code)
	}
}

func TestOAuthPersistenceIdentityMismatchCanReauthorize(t *testing.T) {
	a := fixture(t)
	first := issuePersistedGrant(t, a)
	if _, err := a.Store.Rotate(); err != nil {
		t.Fatal(err)
	}
	a = restartOAuthApp(t, a)
	if a.OAuth.StorageError() == "" {
		t.Fatal("offline identity change was not explained")
	}
	requireOAuthMCP(t, a, first.Access, http.StatusUnauthorized)
	next := issuePersistedGrant(t, a)
	if a.OAuth.StorageError() != "" {
		t.Fatal("successful new authorization did not clear identity warning")
	}
	a = restartOAuthApp(t, a)
	requireOAuthMCP(t, a, next.Access, http.StatusOK)
	requireOAuthMCP(t, a, first.Access, http.StatusUnauthorized)
}

func TestOAuthGooglePersistentLinkReusesRefreshToken(t *testing.T) {
	a := fixture(t)
	first := issuePersistedGrant(t, a)
	secret := a.Store.Secrets()
	a.OAuth.mu.Lock()
	refresh := a.OAuth.refresh[digest(first.Refresh)]
	refresh.Expires = time.Now().Add(time.Minute)
	a.OAuth.refresh[digest(first.Refresh)] = refresh
	a.OAuth.mu.Unlock()
	for i := 0; i < 3; i++ {
		// Google Persistent Linking retains the originally issued refresh token.
		w := oauthPersistenceForm(a, "/oauth/token", url.Values{"grant_type": {"refresh_token"}, "client_id": {secret.ClientID}, "client_secret": {secret.ClientSecret}, "refresh_token": {first.Refresh}}, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("Google-style cached refresh failed on exchange %d: status=%d", i+1, w.Code)
		}
		var next persistedGrant
		if err := json.Unmarshal(w.Body.Bytes(), &next); err != nil {
			t.Fatal(err)
		}
		if next.Refresh != first.Refresh {
			t.Fatal("Google Persistent Linking must return the original refresh credential")
		}
		a = restartOAuthApp(t, a)
		requireOAuthMCP(t, a, next.Access, http.StatusOK)
		if !a.OAuth.refresh[digest(first.Refresh)].Expires.After(time.Now().Add(29 * 24 * time.Hour)) {
			t.Fatal("persistent refresh expiry was not extended")
		}
	}
}
