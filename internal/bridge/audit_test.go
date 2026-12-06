package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestAuditErrorRedactionAndBounds(t *testing.T) {
	a := fixture(t)
	c := a.Store.Config()
	c.Tunnel.NgrokToken = "ngrok-private-test-token"
	c.Tunnel.FRPToken = "frp-private-test-token"
	if err := a.Store.Update(c); err != nil {
		t.Fatal(err)
	}
	s := a.Store.Secrets()
	message := "\x1b[31mpermission denied\x1b[0m\n" + strings.Join([]string{s.Admin, s.Bearer, s.Owner, s.ClientSecret, c.Tunnel.NgrokToken, c.Tunnel.FRPToken}, "\n") + "\nAuthorization: Bearer unrelated-header-value\nAPI_KEY=unrelated-env-value\nhttps://user:private-password@example.com/file"
	a.audit("read", "project", time.Now(), errors.New(message))
	entry := a.auditLog[0]
	encoded, _ := json.Marshal(entry)
	for _, private := range []string{s.Admin, s.Bearer, s.Owner, s.ClientSecret, c.Tunnel.NgrokToken, c.Tunnel.FRPToken, "unrelated-header-value", "unrelated-env-value", "private-password"} {
		if strings.Contains(string(encoded), private) {
			t.Fatal("credential leaked into audit")
		}
	}
	if entry.Success || !strings.Contains(entry.Error, "permission denied") || strings.Contains(entry.Error, "\x1b") {
		t.Fatal("missing readable error summary", entry.Error)
	}
	a.audit("edit", "project", time.Now(), errors.New(strings.Repeat("私", 3000)))
	long := a.auditLog[1].Error
	if len(long) > auditErrorBytes+80 || !utf8.ValidString(long) || !strings.Contains(long, "截断") {
		t.Fatal("unbounded or invalid UTF-8 diagnostic")
	}
	a.audit("read", "project", time.Now(), nil)
	if !a.auditLog[2].Success || a.auditLog[2].Error != "" {
		t.Fatal("success entry must not retain an error")
	}
	a.audit("read", "project", time.Now(), &os.PathError{Op: "open", Path: "missing.txt", Err: os.ErrNotExist})
	if !strings.HasPrefix(a.auditLog[3].Error, "文件或目录不存在。") {
		t.Fatal("missing plain-language failure explanation")
	}
	c = a.Store.Config()
	c.Tunnel.FRPToken = "project"
	if err := a.Store.Update(c); err != nil {
		t.Fatal(err)
	}
	a.audit("read", "project", time.Now(), nil)
	if a.auditLog[4].Workspace != "project" {
		t.Fatal("credential redaction changed a configured workspace label")
	}
}
func TestAuditFailedToolAndEarlyErrors(t *testing.T) {
	a := fixture(t)
	r, err := a.toolResult(context.Background(), "read", "project", func(context.Context) (*mcp.CallToolResult, error) { return nil, errors.New("file is missing") })
	if err != nil || !r.IsError || a.auditLog[0].Error != "file is missing" {
		t.Fatal("normal tool failure was not recorded")
	}
	r, err = a.toolResult(context.Background(), "bash", "project", func(ctx context.Context) (*mcp.CallToolResult, error) {
		r := textResult("PRIVATE_STDOUT_FILE_CONTENTS")
		r.IsError = true
		r.StructuredContent = map[string]any{"exit_code": 7}
		return r, nil
	})
	if err != nil || !strings.Contains(resultText(r), "PRIVATE_STDOUT_FILE_CONTENTS") {
		t.Fatal("MCP tool result changed")
	}
	if strings.Contains(a.auditLog[1].Error, "PRIVATE_STDOUT_FILE_CONTENTS") || !strings.Contains(a.auditLog[1].Error, "7") {
		t.Fatal("audit must use exit code, not combined output")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	called := false
	r, _ = a.toolResult(ctx, "read", "project", func(context.Context) (*mcp.CallToolResult, error) {
		called = true
		return textResult("unexpected"), nil
	})
	if called || !r.IsError || !strings.Contains(a.auditLog[2].Error, "取消") {
		t.Fatal("canceled request missing from history")
	}
	for i := 0; i < cap(a.toolSlots); i++ {
		a.toolSlots <- struct{}{}
	}
	r, _ = a.toolResult(context.Background(), "read", "project", func(context.Context) (*mcp.CallToolResult, error) { t.Fatal("busy tool ran"); return nil, nil })
	if !r.IsError || !strings.Contains(a.auditLog[3].Error, "并发") {
		t.Fatal("busy failure missing")
	}
	for len(a.toolSlots) > 0 {
		<-a.toolSlots
	}
}
func TestAuditBashStderrAndMCPResult(t *testing.T) {
	a := fixture(t)
	secret := a.Store.Secrets().Owner
	diagnostic := "missing-helper: command not found\\n" + strings.Repeat("  at synthetic-stack-frame\\n", 12) + secret + "\\n"
	command := fmt.Sprintf("printf PRIVATE_STDOUT_CANARY; printf '%s' >&2; exit 17", diagnostic)
	result := make(chan *mcp.CallToolResult, 1)
	go func() {
		r, _ := a.toolResult(context.Background(), "bash", "project", func(ctx context.Context) (*mcp.CallToolResult, error) {
			return a.bashTool(ctx, BashArgs{Workspace: "project", Command: command})
		})
		result <- r
	}()
	deadline := time.Now().Add(3 * time.Second)
	for len(a.Approvals.List()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	pending := a.Approvals.List()
	if len(pending) != 1 {
		t.Fatal("test approval missing")
	}
	a.Approvals.Decide(pending[0].ID, true)
	r := <-result
	if !r.IsError || !strings.Contains(resultText(r), "PRIVATE_STDOUT_CANARY") || r.StructuredContent.(map[string]any)["exit_code"] != 17 {
		t.Fatal("Pi-style Bash result changed")
	}
	a.auditMu.Lock()
	entry := a.auditLog[len(a.auditLog)-1]
	a.auditMu.Unlock()
	if entry.Success || !strings.Contains(entry.Error, "退出码 17") || !strings.Contains(entry.Error, "command not found") {
		t.Fatal("Bash failure cause missing", entry.Error)
	}
	if strings.Contains(entry.Error, "PRIVATE_STDOUT_CANARY") || strings.Contains(entry.Error, secret) || strings.Contains(entry.Error, command) {
		t.Fatal("stdout, credentials or command leaked into history")
	}
}
func TestAuditAdminVisibilityAndRetention(t *testing.T) {
	a := fixture(t)
	for i := 0; i < 202; i++ {
		a.audit("read", fmt.Sprintf("workspace-%d", i), time.Now(), errors.New("diagnostic-message"))
	}
	if len(a.auditLog) != 200 || a.auditLog[0].Workspace != "workspace-2" {
		t.Fatal("retention changed")
	}
	w := adminRequest(a, "GET", "/api/state", a.Store.Secrets().Admin, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"error":"diagnostic-message"`) {
		t.Fatal("admin API missing failure details")
	}
	w = adminRequest(a, "GET", "/api/state", "", "")
	if w.Code != 401 || strings.Contains(w.Body.String(), "diagnostic-message") {
		t.Fatal("audit details leaked without admin authentication")
	}
}

func TestAuditBashTimeoutDoesNotRecordStdout(t *testing.T) {
	a := fixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result := make(chan *mcp.CallToolResult, 1)
	go func() {
		r, _ := a.toolResult(ctx, "bash", "project", func(callCtx context.Context) (*mcp.CallToolResult, error) {
			return a.bashTool(callCtx, BashArgs{Workspace: "project", Command: "printf PRIVATE_TIMEOUT_STDOUT; sleep 20", Timeout: number(.1)})
		})
		result <- r
	}()
	deadline := time.Now().Add(2 * time.Second)
	for len(a.Approvals.List()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	pending := a.Approvals.List()
	if len(pending) != 1 {
		t.Fatal("test approval missing")
	}
	a.Approvals.Decide(pending[0].ID, true)
	r := <-result
	if !r.IsError || !strings.Contains(resultText(r), "PRIVATE_TIMEOUT_STDOUT") {
		t.Fatal("MCP timeout result lost partial output")
	}
	if len(a.auditLog) != 1 || !strings.Contains(a.auditLog[0].Error, "命令超时") || strings.Contains(a.auditLog[0].Error, "PRIVATE_TIMEOUT_STDOUT") {
		t.Fatal("timeout audit leaked stdout or missed cause")
	}
}
