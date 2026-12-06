package bridge

import (
	"context"
	"net/http"
	"slices"
	"sort"
	"sync"
	"time"
)

const maxDiagnosticHistory = 200
const maxDiagnosticActive = 128

type httpDiagnostic struct {
	ID            uint64    `json:"id"`
	Started       time.Time `json:"started"`
	Method        string    `json:"method"`
	Path          string    `json:"path"`
	RPCMethods    []string  `json:"rpc_methods,omitempty"`
	Tool          string    `json:"tool,omitempty"`
	Auth          string    `json:"auth,omitempty"`
	Grant         string    `json:"grant,omitempty"`
	ErrorCode     string    `json:"error_code,omitempty"`
	Status        int       `json:"status"`
	Milliseconds  int64     `json:"milliseconds"`
	ResponseBytes int64     `json:"response_bytes"`
	Active        bool      `json:"active"`
	Cancelled     bool      `json:"cancelled,omitempty"`
	WriteFailed   bool      `json:"write_failed,omitempty"`
	RPCError      bool      `json:"rpc_error,omitempty"`
}

type requestDiagnostics struct {
	mu       sync.Mutex
	next     uint64
	started  time.Time
	active   map[uint64]*httpDiagnostic
	history  []httpDiagnostic
	overflow int
}

type diagnosticRef struct {
	owner *requestDiagnostics
	id    uint64
}
type diagnosticContextKey struct{}

func noteRequest(ctx context.Context, change func(*httpDiagnostic)) {
	ref, _ := ctx.Value(diagnosticContextKey{}).(diagnosticRef)
	if ref.owner == nil {
		return
	}
	ref.owner.mu.Lock()
	defer ref.owner.mu.Unlock()
	if entry := ref.owner.active[ref.id]; entry != nil {
		change(entry)
	}
}

func safeDiagnosticPath(path string) string {
	switch path {
	case "/mcp", "/oauth/authorize", "/oauth/complete", "/oauth/register", "/oauth/token", "/oauth/revoke", "/.well-known/oauth-authorization-server", "/.well-known/oauth-protected-resource", "/.well-known/oauth-protected-resource/mcp":
		return path
	default:
		return "(other)"
	}
}

func noteRPC(ctx context.Context, method string, failed bool) {
	switch method {
	case "initialize", "notifications/initialized", "notifications/cancelled", "ping", "tools/list", "tools/call", "resources/list", "resources/templates/list", "resources/read", "prompts/list", "prompts/get":
	default:
		method = "(other)"
	}
	noteRequest(ctx, func(entry *httpDiagnostic) {
		if !slices.Contains(entry.RPCMethods, method) && len(entry.RPCMethods) < 8 {
			entry.RPCMethods = append(entry.RPCMethods, method)
		}
		entry.RPCError = entry.RPCError || failed
	})
}

// Metadata only: never read request bodies, raw URLs, headers, tokens or tool
// arguments here. MCP operation names come from the SDK's receiving middleware.
func (a *App) tracePublic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/healthz" || r.URL.Path == "/auth.css" {
			next.ServeHTTP(w, r)
			return
		}
		d := &a.diagnostics
		d.mu.Lock()
		if len(d.active) >= maxDiagnosticActive {
			d.overflow++
			d.mu.Unlock()
			defer func() { d.mu.Lock(); d.overflow--; d.mu.Unlock() }()
			next.ServeHTTP(w, r)
			return
		}
		if d.active == nil {
			d.active = make(map[uint64]*httpDiagnostic)
		}
		d.next++
		method := r.Method
		switch method {
		case "GET", "POST", "PUT", "DELETE", "HEAD", "OPTIONS", "PATCH":
		default:
			method = "OTHER"
		}
		entry := &httpDiagnostic{ID: d.next, Started: time.Now(), Method: method, Path: safeDiagnosticPath(r.URL.Path), Active: true}
		d.active[entry.ID] = entry
		d.mu.Unlock()
		ctx := context.WithValue(r.Context(), diagnosticContextKey{}, diagnosticRef{d, entry.ID})
		rw := &diagnosticWriter{ResponseWriter: w, ctx: ctx}
		defer func() {
			rw.mu.Lock()
			status, count, failed := rw.status, rw.count, rw.failed
			rw.mu.Unlock()
			cancelled := ctx.Err() != nil
			if status == 0 && !cancelled {
				status = http.StatusOK
			}
			d.mu.Lock()
			defer d.mu.Unlock()
			entry.Status, entry.ResponseBytes, entry.WriteFailed = status, count, failed
			entry.Milliseconds, entry.Active, entry.Cancelled = time.Since(entry.Started).Milliseconds(), false, cancelled
			delete(d.active, entry.ID)
			d.history = append(d.history, *entry)
			if len(d.history) > maxDiagnosticHistory {
				d.history = d.history[len(d.history)-maxDiagnosticHistory:]
			}
		}()
		next.ServeHTTP(rw, r.WithContext(ctx))
	})
}

// Unwrap preserves ResponseController's streaming and deadline operations.
type diagnosticWriter struct {
	http.ResponseWriter
	ctx    context.Context
	mu     sync.Mutex
	status int
	count  int64
	failed bool
}

func (w *diagnosticWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
func (w *diagnosticWriter) WriteHeader(status int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if status >= 100 && status < 200 {
		w.ResponseWriter.WriteHeader(status)
		return
	}
	if w.status == 0 {
		w.status = status
		w.ResponseWriter.WriteHeader(status)
	}
}
func (w *diagnosticWriter) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(b)
	w.count += int64(n)
	w.failed = w.failed || err != nil
	return n, err
}

func (d *requestDiagnostics) snapshot() map[string]any {
	d.mu.Lock()
	defer d.mu.Unlock()
	entries := make([]httpDiagnostic, 0, len(d.history)+len(d.active))
	for _, entry := range d.history {
		entry.RPCMethods = slices.Clone(entry.RPCMethods)
		entries = append(entries, entry)
	}
	for _, active := range d.active {
		entry := *active
		entry.RPCMethods = slices.Clone(entry.RPCMethods)
		entry.Milliseconds = time.Since(entry.Started).Milliseconds()
		entries = append(entries, entry)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].ID > entries[j].ID })
	return map[string]any{"since": d.started, "active_count": len(d.active) + d.overflow, "unlisted_active": d.overflow, "requests": entries}
}

func (o *OAuth) diagnosticSummary() map[string]any {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.syncStorageIdentityLocked()
	now := time.Now()
	access, refresh := 0, 0
	var latest time.Time
	for _, token := range o.access {
		if now.Before(token.Expires) {
			access++
			if token.Expires.After(latest) {
				latest = token.Expires
			}
		}
	}
	for _, token := range o.refresh {
		if now.Before(token.Expires) {
			refresh++
		}
	}
	return map[string]any{"active_access": access, "active_refresh": refresh, "latest_access_expiry": latest, "registered_clients": len(o.clients), "storage_issue": o.storageError != ""}
}
