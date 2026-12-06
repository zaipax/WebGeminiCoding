package bridge

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

func TestHTTPLanguageAPIAndUserData(t *testing.T) {
	a := fixture(t)
	for _, locale := range []string{"en", "zh-CN"} {
		r := httptest.NewRequest("GET", "http://"+a.Store.Config().AdminListen+"/api/state", nil)
		r.RemoteAddr = "127.0.0.1:23456"
		r.Header.Set("Accept-Language", locale)
		w := httptest.NewRecorder()
		a.AdminHandler().ServeHTTP(w, r)
		want := "管理密钥无效"
		if locale == "en" {
			want = "Invalid admin key"
		}
		if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), want) || w.Header().Get("Content-Language") != locale {
			t.Fatalf("localized API error: locale=%s status=%d", locale, w.Code)
		}
	}
	original := map[string]any{"config": map[string]string{"name": "管理密钥", "path": "C:/Projects/允许读取"}, "audit": []AuditEntry{{Workspace: "允许读取", Error: "操作权限不足。\nC:/Projects/管理密钥/file.txt"}}, "oauth_storage_error": "连接地址或连接凭据已变化，旧认证记录未载入；请重新连接并完成授权。"}
	localized := localizeReply(original, "en").(map[string]any)
	if localized["config"].(map[string]string)["name"] != "管理密钥" || localized["audit"].([]AuditEntry)[0].Workspace != "允许读取" {
		t.Fatal("localization changed user configuration")
	}
	if localized["audit"].([]AuditEntry)[0].Error != "Permission denied.\nC:/Projects/管理密钥/file.txt" || original["audit"].([]AuditEntry)[0].Error != "操作权限不足。\nC:/Projects/管理密钥/file.txt" {
		t.Fatal("localization changed user paths or stored audit data")
	}
}

func TestHTTPLanguageOAuthConsentAndReturn(t *testing.T) {
	a := fixture(t)
	secret := a.Store.Secrets()
	q := url.Values{"client_id": {secret.ClientID}, "redirect_uri": {"https://oauth-redirect.googleusercontent.com/r/test-app"}, "response_type": {"code"}, "code_challenge": {digest(randomToken())}, "code_challenge_method": {"S256"}, "resource": {a.Store.Config().PublicURL + "/mcp"}, "lang": {"en"}}
	w := publicRequest(a, "GET", "/oauth/authorize?"+q.Encode(), "", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Allow Gemini to connect") || !strings.Contains(w.Body.String(), `lang="en"`) || !strings.Contains(w.Header().Get("Content-Security-Policy"), "script-src 'none'") {
		t.Fatalf("English consent or CSP missing: status=%d", w.Code)
	}
	flow := regexp.MustCompile(`name="flow" value="([^"]+)"`).FindStringSubmatch(w.Body.String())
	if len(flow) != 2 || !strings.Contains(w.Body.String(), "简体中文") {
		t.Fatal("language switch or consent nonce missing")
	}
	cookies := w.Result().Cookies()
	if len(cookies) != 1 || cookies[0].Value != "en" || !cookies[0].HttpOnly || cookies[0].Path != "/oauth" {
		t.Fatal("language cookie contains unexpected state")
	}
	w = oauthPersistenceForm(a, "/oauth/authorize", url.Values{"flow": {flow[1]}, "decision": {"deny"}, "lang": {"en"}}, nil)
	if w.Code != 303 || !strings.Contains(w.Header().Get("Location"), "lang=en") {
		t.Fatal("language not preserved on same-origin return")
	}
	location := w.Header().Get("Location")
	w = publicRequest(a, "GET", location, "", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Continue to Gemini or your client") || !strings.Contains(w.Header().Get("Content-Security-Policy"), "script-src 'none'") {
		t.Fatal("English return page or CSP missing")
	}
	if publicRequest(a, "GET", "/i18n.js", "", "").Code != 404 {
		t.Fatal("admin language script unexpectedly exposed on the public port")
	}
}

func TestHTTPLanguageScriptCatalog(t *testing.T) {
	a := fixture(t)
	w := adminRequest(a, "GET", "/i18n.js", "", "")
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "application/javascript") || !strings.Contains(w.Body.String(), "window.WebGeminiMessages=") {
		t.Fatal("language bundle missing")
	}
	b, _ := webFiles.ReadFile("web/locales.json")
	var data any
	if err := json.Unmarshal(b, &data); err != nil {
		t.Fatal(err)
	}
}
