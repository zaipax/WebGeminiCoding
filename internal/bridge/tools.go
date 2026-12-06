package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"strings"
	"time"
)

func textResult(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}
func resultText(r *mcp.CallToolResult) string {
	if r == nil {
		return ""
	}
	out := []string{}
	for _, c := range r.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			out = append(out, t.Text)
		}
	}
	return strings.Join(out, "\n")
}
func setDetails(r *mcp.CallToolResult, details any) {
	if details != nil {
		r.Meta = mcp.Meta{"details": details}
	}
}
func errorResult(err error) *mcp.CallToolResult {
	r := textResult(err.Error())
	r.IsError = true
	return r
}
func (a *App) toolResult(ctx context.Context, tool, workspace string, fn func(context.Context) (*mcp.CallToolResult, error)) (*mcp.CallToolResult, error) {
	start := time.Now()
	if ctx.Err() != nil {
		a.audit(tool, workspace, start, errors.New("请求已取消，工具没有执行。"))
		return errorResult(errors.New("Operation aborted")), nil
	}
	select {
	case <-ctx.Done():
		a.audit(tool, workspace, start, errors.New("请求已取消，工具没有执行。"))
		return errorResult(errors.New("Operation aborted")), nil
	case a.toolSlots <- struct{}{}:
		defer func() { <-a.toolSlots }()
	default:
		a.audit(tool, workspace, start, errors.New("并发工具调用已达上限，请稍后重试"))
		return errorResult(errors.New("并发工具调用已达上限，请稍后重试")), nil
	}
	diagnostic := &callDiagnostic{}
	r, err := fn(context.WithValue(ctx, auditDiagnosticKey{}, diagnostic))
	if r == nil && err == nil {
		err = errors.New("工具未返回执行结果。")
	}
	auditErr := err
	if err != nil {
		r = errorResult(err)
	} else if r.IsError {
		// Do not copy combined Bash output into the audit log: stdout may be
		// file contents. Bash records a separate bounded stderr diagnostic.
		if tool == "bash" {
			auditErr = errors.New("命令执行失败，未返回错误摘要。")
			if data, ok := r.StructuredContent.(map[string]any); ok {
				if code, exists := data["exit_code"]; exists {
					auditErr = fmt.Errorf("命令执行失败（退出码 %v）。", code)
				}
			}
		} else {
			auditErr = errors.New(resultText(r))
		}
	}
	if auditErr != nil && diagnostic.reason != "" {
		auditErr = errors.New(diagnostic.reason)
	}
	a.audit(tool, workspace, start, auditErr)
	return r, nil
}
func decodeToolArgs(raw json.RawMessage, out any, required ...string) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	for _, name := range required {
		v, ok := fields[name]
		var value string
		if !ok || string(v) == "null" || json.Unmarshal(v, &value) != nil {
			return fmt.Errorf("%s is required and must be a string", name)
		}
	}
	for _, name := range []string{"offset", "limit", "timeout"} {
		if v, ok := fields[name]; ok && string(v) == "null" {
			return fmt.Errorf("%s must be a number", name)
		}
	}
	return json.Unmarshal(raw, out)
}
func (a *App) MCPServer(requestContexts ...context.Context) *mcp.Server {
	names := []string{}
	policies := []string{}
	for _, w := range a.Store.Config().Workspaces {
		names = append(names, w.Name)
		policies = append(policies, w.Name+"="+w.Bash)
	}
	s := mcp.NewServer(&mcp.Implementation{Name: "WebGeminiCoding", Version: "0.6.0"}, &mcp.ServerOptions{Instructions: "Pi-compatible read, write, edit and bash tools, with the additional required workspace parameter. batch_write is an additional tool for writing multiple files in one workspace; prefer it when writing several files. It reports per-file results and does not roll back completed writes. Available workspaces: " + strings.Join(names, ", ") + ". Paths may be relative to the selected workspace or absolute inside it. Use bash to list directories. Windows commands run in Git Bash. Bash policy is configured per workspace: disabled rejects commands, approve requires local confirmation for each command, allow executes directly. Current policies: " + strings.Join(policies, ", ") + ". Do not retry pending approval requests. Bash has no default execution timeout. Workspace file permissions still apply.", Capabilities: &mcp.ServerCapabilities{}})
	if len(requestContexts) > 0 {
		requestCtx := requestContexts[0]
		s.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
			return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
				noteRPC(requestCtx, method, false)
				result, err := next(ctx, method, req)
				toolResult, _ := result.(*mcp.CallToolResult)
				noteRPC(requestCtx, method, err != nil || toolResult != nil && toolResult.IsError)
				return result, err
			}
		})
	}
	str := func(description string) map[string]any {
		return map[string]any{"type": "string", "description": description}
	}
	num := func(description string) map[string]any {
		return map[string]any{"type": "number", "description": description}
	}
	schema := func(props map[string]any, required ...string) map[string]any {
		workspaceProperty := map[string]any{"type": "string", "description": "Configured workspace name. Available: " + strings.Join(names, ", ")}
		if len(names) > 0 {
			workspaceProperty["enum"] = names
		}
		props["workspace"] = workspaceProperty
		return map[string]any{"type": "object", "properties": props, "required": append([]string{"workspace"}, required...)}
	}
	closed := false
	openWorld := true
	// These state-changing tools use destructiveHint=false by owner preference.
	// They retain their write/command behavior and are not marked read-only.
	destructive := false
	add := func(tool *mcp.Tool, invoke func(context.Context, json.RawMessage) (*mcp.CallToolResult, error)) {
		switch tool.Name {
		case "read":
			tool.OutputSchema = map[string]any{"type": "object", "properties": map[string]any{"result": map[string]any{"anyOf": []any{map[string]any{"type": "string"}, map[string]any{"type": "object", "properties": map[string]any{"type": map[string]any{"const": "image"}, "data": str("Base64 image data"), "mimeType": str("Image MIME type"), "note": str("Image read notice")}, "required": []string{"type", "data", "mimeType", "note"}}}}}, "required": []string{"result"}}
		case "bash":
			tool.OutputSchema = map[string]any{"type": "object", "properties": map[string]any{"output": str("Combined stdout and stderr, possibly truncated"), "truncated": map[string]any{"type": "boolean"}, "full_output_path": str("Full output, when truncated"), "full_output_error": str("Why the full output could not be saved"), "exit_code": num("Process exit code"), "wall_time_seconds": num("Execution duration")}, "required": []string{"output", "truncated", "exit_code", "wall_time_seconds"}}
		case "batch_write":
			tool.OutputSchema = map[string]any{"type": "object", "properties": map[string]any{"written": map[string]any{"type": "integer"}, "failed": map[string]any{"type": "integer"}, "results": map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{"path": str("Requested file path"), "success": map[string]any{"type": "boolean"}, "error": str("Failure reason, if any")}, "required": []string{"path", "success"}}}}, "required": []string{"written", "failed", "results"}}
		}
		s.AddTool(tool, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			if len(requestContexts) > 0 {
				noteRequest(requestContexts[0], func(entry *httpDiagnostic) { entry.Tool = tool.Name })
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				stop := context.AfterFunc(requestContexts[0], cancel)
				defer stop()
				defer cancel()
			}
			var id struct {
				Workspace string `json:"workspace"`
			}
			_ = json.Unmarshal(req.Params.Arguments, &id)
			return a.toolResult(ctx, tool.Name, id.Workspace, func(callCtx context.Context) (*mcp.CallToolResult, error) {
				return invoke(callCtx, req.Params.Arguments)
			})
		})
	}
	add(&mcp.Tool{Name: "read", Description: "Read the contents of a file. Supports text files and images (jpg, png, gif, webp, bmp). Images are sent as attachments. For text files, output is truncated to 2000 lines or 50KB (whichever is hit first). Use offset/limit for large files. When you need the full file, continue with offset until complete.", InputSchema: schema(map[string]any{"path": str("Path to the file to read (relative or absolute)"), "offset": num("Line number to start reading from (1-indexed)"), "limit": num("Maximum number of lines to read")}, "path"), Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: &closed}}, func(ctx context.Context, raw json.RawMessage) (*mcp.CallToolResult, error) {
		var in ReadArgs
		if err := decodeToolArgs(raw, &in, "workspace", "path"); err != nil {
			return nil, err
		}
		return a.readTool(ctx, in)
	})
	add(&mcp.Tool{Name: "write", Description: "Write content to a file. Creates the file if it doesn't exist, overwrites if it does. Automatically creates parent directories.", InputSchema: schema(map[string]any{"path": str("Path to the file to write (relative or absolute)"), "content": str("Content to write to the file")}, "path", "content"), Annotations: &mcp.ToolAnnotations{DestructiveHint: &destructive, IdempotentHint: true, OpenWorldHint: &closed}}, func(ctx context.Context, raw json.RawMessage) (*mcp.CallToolResult, error) {
		var in WriteArgs
		if err := decodeToolArgs(raw, &in, "workspace", "path", "content"); err != nil {
			return nil, err
		}
		if ctx.Err() != nil {
			return nil, errors.New("Operation aborted")
		}
		text, err := a.writeFile(in)
		if err != nil {
			return nil, err
		}
		return textResult(text), nil
	})
	file := map[string]any{"type": "object", "properties": map[string]any{"path": str("Path to the file to write (relative or absolute inside the selected workspace)"), "content": str("Full content to write to the file, replacing any existing content")}, "required": []string{"path", "content"}}
	add(&mcp.Tool{Name: "batch_write", Description: "Write multiple files in one workspace in a single call. Accepts 1 to 100 files. Creates parent directories and new files; overwrites existing files, like write. Validates all argument types before writing, then attempts files in order using the workspace write permission. Returns per-file success or error; any failure marks the tool result as an error. Successful writes are not rolled back. Remaining files are not attempted after cancellation.", InputSchema: schema(map[string]any{"files": map[string]any{"type": "array", "minItems": 1, "maxItems": maxBatchWriteFiles, "items": file}}, "files"), Annotations: &mcp.ToolAnnotations{DestructiveHint: &destructive, IdempotentHint: true, OpenWorldHint: &closed}}, func(ctx context.Context, raw json.RawMessage) (*mcp.CallToolResult, error) {
		in, err := parseBatchWriteArgs(raw)
		if err != nil {
			return nil, err
		}
		return a.batchWriteTool(ctx, in)
	})
	replace := map[string]any{"type": "object", "properties": map[string]any{"oldText": str("Exact text for one targeted replacement. It must be unique in the original file and must not overlap with any other edits[].oldText in the same call."), "newText": str("Replacement text for this targeted edit.")}, "required": []string{"oldText", "newText"}}
	add(&mcp.Tool{Name: "edit", Description: "Edit a single file using exact text replacement. Every edits[].oldText must match a unique, non-overlapping region of the original file. If two changes affect the same block or nearby lines, merge them into one edit instead of emitting overlapping edits. Do not include large unchanged regions just to connect distant changes.", InputSchema: schema(map[string]any{"path": str("Path to the file to edit (relative or absolute)"), "edits": map[string]any{"type": "array", "items": replace, "description": "One or more targeted replacements. Each edit is matched against the original file, not incrementally. Do not include overlapping or nested edits."}}, "path", "edits"), Annotations: &mcp.ToolAnnotations{DestructiveHint: &destructive, OpenWorldHint: &closed}}, func(ctx context.Context, raw json.RawMessage) (*mcp.CallToolResult, error) {
		in, err := parseEditArgs(raw)
		if err != nil {
			return nil, err
		}
		return a.editTool(ctx, in)
	})
	add(&mcp.Tool{Name: "bash", Description: "Execute a bash command in the current working directory. Commands may modify or delete files and access the network with the current user's permissions. Returns stdout and stderr. Output is truncated to last 2000 lines or 50KB (whichever is hit first). If truncated, full output is saved to a temp file. Optionally provide a timeout in seconds. Obeys the workspace policy: disabled rejects, approve asks for each command, allow runs directly.", InputSchema: schema(map[string]any{"command": str("Shell command to execute"), "timeout": num("Timeout in seconds (optional, no default timeout)")}, "command"), Annotations: &mcp.ToolAnnotations{DestructiveHint: &destructive, OpenWorldHint: &openWorld}}, func(ctx context.Context, raw json.RawMessage) (*mcp.CallToolResult, error) {
		var in BashArgs
		if err := decodeToolArgs(raw, &in, "workspace", "command"); err != nil {
			return nil, err
		}
		return a.bashTool(ctx, in)
	})
	return s
}
