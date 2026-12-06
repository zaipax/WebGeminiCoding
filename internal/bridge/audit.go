package bridge

import (
	"context"
	"errors"
	"io"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

const auditErrorBytes = 2048

type AuditEntry struct {
	Time         time.Time `json:"time"`
	Tool         string    `json:"tool"`
	Workspace    string    `json:"workspace"`
	Success      bool      `json:"success"`
	Milliseconds int64     `json:"milliseconds"`
	Error        string    `json:"error,omitempty"`
}
type auditDiagnosticKey struct{}
type callDiagnostic struct{ reason string }

func noteAuditFailure(ctx context.Context, reason string) {
	if d, ok := ctx.Value(auditDiagnosticKey{}).(*callDiagnostic); ok {
		d.reason = reason
	}
}

var auditANSI = regexp.MustCompile("\x1b(?:\\[[0-?]*[ -/]*[@-~]|\\][^\x07\x1b]*(?:\x07|\x1b\\\\))")
var auditCredentialLine = regexp.MustCompile(`(?i)(authorization\s*:|bearer\s+\S+|\b[\w-]*(?:token|secret|password|passwd|api[_-]?key)["']?\s*[:=])`)
var auditURLCredentials = regexp.MustCompile(`(?i)(https?://)[^/\s:@]+:[^/\s@]+@`)

func (a *App) safeAuditText(text string, maxBytes int) string {
	text = auditANSI.ReplaceAllString(text, "")
	text = strings.ReplaceAll(strings.ReplaceAll(text, "\r\n", "\n"), "\r", "\n")
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, strings.ToValidUTF8(text, "�"))
	sec := a.Store.Secrets()
	cfg := a.Store.Config()
	secrets := []string{sec.Admin, sec.Bearer, sec.Owner, sec.ClientSecret, cfg.Tunnel.NgrokToken, cfg.Tunnel.FRPToken}
	sort.Slice(secrets, func(i, j int) bool { return len(secrets[i]) > len(secrets[j]) })
	for _, secret := range secrets {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "[凭据已隐藏]")
		}
	}
	text = auditURLCredentials.ReplaceAllString(text, "${1}[凭据已隐藏]@")
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if auditCredentialLine.MatchString(line) {
			lines[i] = "[包含凭据的诊断行已隐藏]"
		}
	}
	text = strings.TrimSpace(strings.Join(lines, "\n"))
	if len(text) > maxBytes {
		text = utf8Head(text, maxBytes) + "\n[错误摘要已截断]"
	}
	return text
}
func (a *App) audit(tool, workspace string, start time.Time, err error) {
	label := a.auditWorkspaceLabel(workspace)
	e := AuditEntry{Time: time.Now(), Tool: tool, Workspace: label, Success: err == nil, Milliseconds: time.Since(start).Milliseconds()}
	if err != nil {
		e.Error = a.safeAuditText(friendlyAuditMessage(err), auditErrorBytes)
		if e.Error == "" {
			e.Error = "工具执行失败，未返回具体原因。"
		}
	}
	a.auditMu.Lock()
	defer a.auditMu.Unlock()
	a.auditLog = append(a.auditLog, e)
	if len(a.auditLog) > 200 {
		a.auditLog = a.auditLog[len(a.auditLog)-200:]
	}
	a.persistAuditLocked()
}

func (a *App) auditWorkspaceLabel(workspace string) string {
	label := workspace
	known := false
	for _, w := range a.Store.Config().Workspaces {
		if w.Name == workspace {
			known = true
			break
		}
	}
	if !known {
		label = a.safeAuditText(workspace, 96)
	}
	return label
}

func friendlyAuditMessage(err error) string {
	message := err.Error()
	hint := ""
	switch {
	case errors.Is(err, os.ErrNotExist):
		hint = "文件或目录不存在。"
	case errors.Is(err, os.ErrPermission):
		hint = "操作权限不足。"
	case errors.Is(err, context.Canceled) || message == "Operation aborted":
		hint = "请求已取消。"
	case strings.HasPrefix(message, "Unknown workspace "):
		hint = "找不到工作区，请检查所选名称。"
	case message == "Path is outside the selected workspace":
		hint = "访问路径超出该工作区允许范围。"
	case strings.Contains(message, "not a regular file. Use bash to list directories"):
		hint = "read 只能读取文件；列目录请使用 Bash。"
	case strings.Contains(message, "does not allow"):
		hint = "该工作区未开放这项权限。"
	case strings.HasPrefix(message, "Invalid timeout:"):
		hint = "命令超时参数无效。"
	}
	if hint != "" {
		return hint + "\n" + message
	}
	return message
}

// stderr is kept separately so failure history never copies combined stdout.
type diagnosticBuffer struct {
	mu   sync.Mutex
	data []byte
}

func (b *diagnosticBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n := len(p)
	const keep = 8192
	if n >= keep {
		b.data = append(b.data[:0], p[n-keep:]...)
	} else {
		overflow := len(b.data) + n - keep
		if overflow > 0 {
			copy(b.data, b.data[overflow:])
			b.data = b.data[:len(b.data)-overflow]
		}
		b.data = append(b.data, p...)
	}
	return n, nil
}
func (b *diagnosticBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	text := strings.TrimSpace(strings.ToValidUTF8(string(b.data), "�"))
	lines := strings.Split(text, "\n")
	if len(lines) > 8 {
		// Keep the exception headline as well as the final diagnostic lines.
		// Taking only the tail would hide the cause above a long stack trace.
		selected := append([]string{}, lines[:3]...)
		selected = append(selected, "[中间诊断已省略]")
		lines = append(selected, lines[len(lines)-5:]...)
	}
	return strings.Join(lines, "\n")
}

type diagnosticStderr struct {
	target  io.Writer
	capture *diagnosticBuffer
}

func (w diagnosticStderr) Write(p []byte) (int, error) {
	n, err := w.target.Write(p)
	_, _ = w.capture.Write(p[:n])
	return n, err
}
func bashAuditReason(prefix, stderr string) string {
	if stderr == "" {
		return prefix
	}
	lower := strings.ToLower(stderr)
	switch {
	case strings.Contains(lower, "command not found") || strings.Contains(lower, "not recognized as"):
		prefix += " 找不到所需命令，请检查安装和 PATH。"
	case strings.Contains(lower, "permission denied") || strings.Contains(lower, "access is denied"):
		prefix += " 操作权限不足。"
	case strings.Contains(lower, "no such file or directory") || strings.Contains(lower, "cannot find the file"):
		prefix += " 文件或目录不存在。"
	}
	return prefix + "\n" + stderr
}
