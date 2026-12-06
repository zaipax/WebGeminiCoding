package bridge

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func callBatchWrite(t *testing.T, a *App, args any) (bool, BatchWriteResult) {
	t.Helper()
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "batch_write", "arguments": args}})
	if err != nil {
		t.Fatal(err)
	}
	w := publicRequest(a, "POST", "/mcp", a.Store.Secrets().Bearer, string(body))
	var response struct {
		Error  json.RawMessage
		Result struct {
			IsError           bool
			StructuredContent BatchWriteResult
		}
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &response) != nil || len(response.Error) > 0 {
		t.Fatalf("MCP batch_write: %d %s", w.Code, w.Body.String())
	}
	return response.Result.IsError, response.Result.StructuredContent
}

func TestToolsWriteToolAnnotations(t *testing.T) {
	a := fixture(t)
	w := publicRequest(a, "POST", "/mcp", a.Store.Secrets().Bearer, `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)
	var response struct {
		Result struct {
			Tools []struct {
				Name        string
				Annotations map[string]*bool
			}
		}
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, tool := range response.Result.Tools {
		if tool.Name != "write" && tool.Name != "edit" && tool.Name != "batch_write" && tool.Name != "bash" {
			continue
		}
		seen++
		for _, key := range []string{"destructiveHint", "readOnlyHint"} {
			value := tool.Annotations[key]
			if value == nil || *value {
				t.Errorf("%s must explicitly send %s=false", tool.Name, key)
			}
		}
		openWorld := tool.Annotations["openWorldHint"]
		if openWorld == nil || *openWorld != (tool.Name == "bash") {
			t.Errorf("unexpected open-world hint for %s", tool.Name)
		}
		idempotent := tool.Annotations["idempotentHint"]
		if idempotent == nil || *idempotent != (tool.Name == "write" || tool.Name == "batch_write") {
			t.Errorf("unexpected idempotent hint for %s", tool.Name)
		}
	}
	if seen != 4 {
		t.Fatalf("found %d state-changing tools", seen)
	}
}

func TestToolsBatchWriteMultipleFiles(t *testing.T) {
	a := fixture(t)
	root := a.Store.Config().Workspaces[0].Path
	if err := os.WriteFile(filepath.Join(root, "existing.txt"), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	files := []BatchWriteFile{{Path: "existing.txt", Content: "new"}, {Path: filepath.Join(root, "src", "中文.txt"), Content: "批量写入\r\n"}, {Path: "empty.txt", Content: ""}}
	isError, result := callBatchWrite(t, a, BatchWriteArgs{Workspace: "project", Files: files})
	if isError || result.Written != 3 || result.Failed != 0 || len(result.Results) != 3 {
		t.Fatalf("batch result: error=%v %+v", isError, result)
	}
	for i, file := range files {
		path := file.Path
		if !filepath.IsAbs(path) {
			path = filepath.Join(root, path)
		}
		content, err := os.ReadFile(path)
		if err != nil || string(content) != file.Content || !result.Results[i].Success || result.Results[i].Path != file.Path {
			t.Errorf("file %q: %q, %v, %+v", file.Path, content, err, result.Results[i])
		}
	}
	a.auditMu.Lock()
	defer a.auditMu.Unlock()
	if len(a.auditLog) != 1 || a.auditLog[0].Tool != "batch_write" || !a.auditLog[0].Success || a.auditLog[0].Workspace != "project" {
		t.Fatal("batch must be recorded once in its workspace", a.auditLog)
	}
}

func TestToolsBatchWritePartialFailuresAndBoundary(t *testing.T) {
	a := fixture(t)
	root := a.Store.Config().Workspaces[0].Path
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("untouched"), 0600); err != nil {
		t.Fatal(err)
	}
	isError, result := callBatchWrite(t, a, BatchWriteArgs{Workspace: "project", Files: []BatchWriteFile{{Path: "first.txt", Content: "first"}, {Path: outside, Content: "private-content-must-not-be-logged"}, {Path: ".", Content: "not a file"}, {Path: "last.txt", Content: "last"}}})
	if !isError || result.Written != 2 || result.Failed != 2 || len(result.Results) != 4 {
		t.Fatalf("partial batch: error=%v %+v", isError, result)
	}
	if !result.Results[0].Success || !result.Results[3].Success || result.Results[1].Error == "" || result.Results[2].Error == "" {
		t.Fatal("partial results do not identify successful and failed files", result)
	}
	for _, name := range []string{"first", "last"} {
		content, err := os.ReadFile(filepath.Join(root, name+".txt"))
		if err != nil || string(content) != name {
			t.Fatal("successful files must remain written", name, err)
		}
	}
	content, err := os.ReadFile(outside)
	if err != nil || string(content) != "untouched" {
		t.Fatal("batch escaped workspace", err)
	}
	a.auditMu.Lock()
	defer a.auditMu.Unlock()
	if len(a.auditLog) != 1 || a.auditLog[0].Success || a.auditLog[0].Error == "" || strings.Contains(a.auditLog[0].Error, "private-content-must-not-be-logged") {
		t.Fatal("partial failure audit is missing or contains file contents", a.auditLog)
	}
}

func TestToolsBatchWriteDeniedWorkspace(t *testing.T) {
	a := fixture(t)
	cfg := a.Store.Config()
	cfg.Workspaces[0].Write = false
	cfg.Workspaces[0].Bash = BashDisabled
	if err := a.Store.Update(cfg); err != nil {
		t.Fatal(err)
	}
	for _, workspace := range []string{"project", "unknown"} {
		isError, _ := callBatchWrite(t, a, BatchWriteArgs{Workspace: workspace, Files: []BatchWriteFile{{Path: "denied.txt", Content: "denied"}}})
		if !isError {
			t.Fatal("batch bypassed workspace permission", workspace)
		}
	}
	if _, err := os.Stat(filepath.Join(cfg.Workspaces[0].Path, "denied.txt")); !os.IsNotExist(err) {
		t.Fatal("denied batch wrote a file", err)
	}
}

func TestToolsBatchWriteInvalidArgumentsBeforeWriting(t *testing.T) {
	for _, raw := range []string{
		`{"files":[{"path":"first.txt","content":"first"}]}`,
		`{"workspace":"project"}`,
		`{"workspace":"project","files":null}`,
		`{"workspace":"project","files":[]}`,
		`{"workspace":"project","files":{}}`,
		`{"workspace":"project","files":[{"path":"first.txt","content":"first"},{}]}`,
		`{"workspace":"project","files":[{"path":"first.txt","content":"first"},{"path":"missing-content.txt"}]}`,
		`{"workspace":"project","files":[{"path":"first.txt","content":"first"},{"path":"null-content.txt","content":null}]}`,
		`{"workspace":"project","files":[{"path":"first.txt","content":"first"},{"path":123,"content":"bad"}]}`,
		`{"workspace":"project","files":[{"path":"first.txt","content":"first"},null]}`,
		`{"workspace":"project","files":[{"path":"first.txt","content":"first"},"bad"]}`,
	} {
		t.Run(raw, func(t *testing.T) {
			a := fixture(t)
			isError, _ := callBatchWrite(t, a, json.RawMessage(raw))
			if !isError {
				t.Fatal("invalid arguments accepted")
			}
			entries, err := os.ReadDir(a.Store.Config().Workspaces[0].Path)
			if err != nil || len(entries) != 0 {
				t.Fatal("argument validation must finish before writing", entries, err)
			}
		})
	}
	a := fixture(t)
	isError, _ := callBatchWrite(t, a, BatchWriteArgs{Workspace: "project", Files: make([]BatchWriteFile, maxBatchWriteFiles+1)})
	if !isError {
		t.Fatal("batch file limit bypassed")
	}
}

func TestToolsBatchWriteSymlinkEscape(t *testing.T) {
	a := fixture(t)
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(a.Store.Config().Workspaces[0].Path, "escape")); err != nil {
		t.Skip("symlinks unavailable")
	}
	isError, result := callBatchWrite(t, a, BatchWriteArgs{Workspace: "project", Files: []BatchWriteFile{{Path: "escape/secret.txt", Content: "denied"}}})
	if !isError || result.Written != 0 || result.Failed != 1 {
		t.Fatal("batch symlink escape accepted", result)
	}
	if _, err := os.Stat(filepath.Join(outside, "secret.txt")); !os.IsNotExist(err) {
		t.Fatal("batch wrote outside through symlink", err)
	}
}

func TestToolsBatchWriteCancellation(t *testing.T) {
	a := fixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r, err := a.batchWriteTool(ctx, BatchWriteArgs{Workspace: "project", Files: []BatchWriteFile{{Path: "canceled.txt", Content: "denied"}}})
	if err != nil || !r.IsError || r.StructuredContent.(BatchWriteResult).Failed != 1 {
		t.Fatal("canceled batch result", r, err)
	}
	if _, err := os.Stat(filepath.Join(a.Store.Config().Workspaces[0].Path, "canceled.txt")); !os.IsNotExist(err) {
		t.Fatal("canceled batch wrote a file", err)
	}
}
