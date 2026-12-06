package bridge

import (
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

type languageCatalog struct {
	UI     map[string]string `json:"ui"`
	Server map[string]string `json:"server"`
	Rules  []struct {
		Pattern     string `json:"pattern"`
		Replacement string `json:"replacement"`
		re          *regexp.Regexp
	} `json:"serverPatterns"`
}

var translations = func() languageCatalog {
	b, err := webFiles.ReadFile("web/locales.json")
	if err != nil {
		panic(err)
	}
	var catalog languageCatalog
	if err := json.Unmarshal(b, &catalog); err != nil {
		panic(err)
	}
	for i := range catalog.Rules {
		catalog.Rules[i].re = regexp.MustCompile(catalog.Rules[i].Pattern)
	}
	return catalog
}()

func requestLocale(r *http.Request) string {
	if value := r.URL.Query().Get("lang"); value == "en" || value == "zh-CN" {
		return value
	}
	if cookie, err := r.Cookie("webgemini-language"); err == nil && (cookie.Value == "en" || cookie.Value == "zh-CN") {
		return cookie.Value
	}
	for _, value := range strings.Split(r.Header.Get("Accept-Language"), ",") {
		value = strings.ToLower(strings.TrimSpace(value))
		if strings.HasPrefix(value, "zh") {
			return "zh-CN"
		}
		if strings.HasPrefix(value, "en") {
			return "en"
		}
	}
	if r.Header.Get("Accept-Language") != "" {
		return "en"
	}
	return "zh-CN"
}

func uiText(locale, source string) string {
	if locale == "en" {
		if text, ok := translations.UI[source]; ok {
			return text
		}
	}
	return source
}

func localizeMessage(source, locale string) string {
	if locale != "en" {
		return source
	}
	lines := strings.Split(source, "\n")
	for i, line := range lines {
		if translated, ok := translations.Server[line]; ok {
			lines[i] = translated
			continue
		}
		for _, rule := range translations.Rules {
			if rule.re.MatchString(line) {
				lines[i] = rule.re.ReplaceAllString(line, rule.Replacement)
				break
			}
		}
	}
	return strings.Join(lines, "\n")
}

// Only known presentation fields are localized. User names, configuration,
// commands, logs and tool results are never passed through a global replacer.
func localizeReply(value any, locale string) any {
	if locale != "en" {
		return value
	}
	switch source := value.(type) {
	case map[string]string:
		copy := make(map[string]string, len(source))
		for key, text := range source {
			if key == "error" || key == "error_description" {
				text = localizeMessage(text, locale)
			}
			copy[key] = text
		}
		return copy
	case map[string]any:
		copy := make(map[string]any, len(source))
		for key, item := range source {
			switch key {
			case "error", "error_description", "audit_storage_error", "oauth_storage_error":
				if text, ok := item.(string); ok {
					item = localizeMessage(text, locale)
				}
			case "audit":
				if entries, ok := item.([]AuditEntry); ok {
					localized := append([]AuditEntry{}, entries...)
					for i := range localized {
						localized[i].Error = localizeMessage(localized[i].Error, locale)
					}
					item = localized
				}
			}
			copy[key] = item
		}
		return copy
	}
	return value
}

func languageURL(r *http.Request, locale string) string {
	query := r.URL.Query()
	query.Set("lang", locale)
	return "/oauth/authorize?" + query.Encode()
}

func serveLanguageScript(w http.ResponseWriter, r *http.Request) {
	catalog, _ := webFiles.ReadFile("web/locales.json")
	script, _ := webFiles.ReadFile("web/i18n.js")
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	_, _ = w.Write([]byte("window.WebGeminiMessages="))
	_, _ = w.Write(catalog)
	_, _ = w.Write([]byte(";\n"))
	_, _ = w.Write(script)
}

func localizedHTTPError(w http.ResponseWriter, message string, status int) {
	http.Error(w, localizeMessage(message, w.Header().Get("Content-Language")), status)
}

func returnLanguageURL(ticket, locale string) string {
	return "/oauth/complete?ticket=" + url.QueryEscape(ticket) + "&lang=" + url.QueryEscape(locale)
}
