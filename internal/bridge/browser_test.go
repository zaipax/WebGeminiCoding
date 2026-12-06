package bridge

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"
)

// Opt-in: runs only in an explicitly authorized isolated browser-test container.
// All credentials and callback targets are synthetic; no Google account is used.
func TestBrowserOAuthCallbackNavigation(t *testing.T) {
	if os.Getenv("WEBGEMINI_BROWSER_TESTS") != "1" {
		t.Skip("isolated browser tests require explicit opt-in")
	}
	for _, chain := range []bool{false, true} {
		t.Run(fmt.Sprintf("callback_redirect_chain=%t", chain), func(t *testing.T) {
			a := fixture(t)
			var callbackHits, clientHits atomic.Int32
			client := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				clientHits.Add(1)
				fmt.Fprint(w, "<html><body>Connection complete</body></html>")
			}))
			defer client.Close()
			callback := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				callbackHits.Add(1)
				if r.Method != "GET" || r.URL.Query().Get("code") == "" || r.URL.Query().Get("state") != "browser-regression" {
					http.Error(w, "Invalid callback", 400)
					return
				}
				if chain {
					http.Redirect(w, r, client.URL+"/complete", http.StatusFound)
					return
				}
				fmt.Fprint(w, "<html><body>Connection complete</body></html>")
			}))
			defer callback.Close()
			c := a.Store.Config()
			c.RedirectURIs = []string{callback.URL + "/callback"}
			if err := a.Store.Update(c); err != nil {
				t.Fatal(err)
			}
			server := httptest.NewUnstartedServer(a.PublicHandler())
			a.Store.mu.Lock()
			a.Store.cfg.Listen = server.Listener.Addr().String()
			a.Store.mu.Unlock()
			server.StartTLS()
			defer server.Close()
			// Use a synthetic registered client so this test isolates navigation,
			// rather than the production Google-only dynamic registration policy.
			a.OAuth.mu.Lock()
			a.OAuth.clients["browser-test-client"] = oauthClient{ID: "browser-test-client", Redirects: []string{callback.URL + "/callback"}, Method: "none"}
			a.OAuth.mu.Unlock()
			q := url.Values{"response_type": {"code"}, "client_id": {"browser-test-client"}, "redirect_uri": {callback.URL + "/callback"}, "state": {"browser-regression"}, "code_challenge": {digest(randomToken())}, "code_challenge_method": {"S256"}}
			target := callback.URL + "/callback"
			if chain {
				target = client.URL + "/complete"
			}
			input, _ := json.Marshal(map[string]string{"authorizeURL": server.URL + "/oauth/authorize?" + q.Encode(), "ownerSecret": a.Store.Secrets().Owner, "expectedURL": target})
			cmd := exec.Command("node", filepath.Join("..", "..", "scripts", "oauth-browser-test.cjs"))
			cmd.Env = os.Environ()
			cmd.Stdin = bytes.NewReader(input)
			output, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("browser navigation failed: callbacks=%d completed=%d\n%s\n%v", callbackHits.Load(), clientHits.Load(), output, err)
			}
			if callbackHits.Load() != 1 || chain && clientHits.Load() != 1 {
				t.Fatalf("unexpected callback chain: callback=%d client=%d", callbackHits.Load(), clientHits.Load())
			}
			t.Log(string(output))
		})
	}
}
