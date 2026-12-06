package bridge

import (
	"context"
	"encoding/json"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"image"
	"image/color"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestCompatibilityUpstreamFixtures(t *testing.T) {
	b, err := os.ReadFile("testdata/pi-fixtures.json")
	if err != nil {
		t.Fatal("Generate fixtures with scripts/pi-oracle.cjs:", err)
	}
	var fixtures struct {
		Commit string
		Cases  []struct {
			Kind, Name string
			Input      json.RawMessage
			Result     json.RawMessage
			Error      string
		}
	}
	if err = json.Unmarshal(b, &fixtures); err != nil {
		t.Fatal(err)
	}
	if fixtures.Commit != "0ae0abb12b3859164f626510537d14c495b26763" {
		t.Fatal("wrong upstream reference")
	}
	for _, tc := range fixtures.Cases {
		t.Run(tc.Kind+"/"+tc.Name, func(t *testing.T) {
			var in struct {
				Text          string
				Bytes         []byte
				Tail          bool
				Offset, Limit *float64
				Edits         []Edit
				Content       string
			}
			if e := json.Unmarshal(tc.Input, &in); e != nil {
				t.Fatal(e)
			}
			var got any
			var e error
			switch tc.Kind {
			case "truncate":
				got = truncateText(in.Text, in.Tail)
			case "read", "edit", "write":
				a := fixture(t)
				root := a.Store.Config().Workspaces[0].Path
				if tc.Kind != "write" {
					data := []byte(in.Text)
					if in.Bytes != nil {
						data = in.Bytes
					}
					if e = os.WriteFile(filepath.Join(root, "file.txt"), data, 0600); e != nil {
						t.Fatal(e)
					}
				}
				if tc.Kind == "read" {
					var r *mcp.CallToolResult
					r, e = a.readTool(context.Background(), ReadArgs{Workspace: "project", Path: "file.txt", Offset: in.Offset, Limit: in.Limit})
					if e == nil {
						value := map[string]any{"text": resultText(r)}
						if r.Meta != nil {
							value["details"] = r.Meta["details"]
						}
						got = value
					}
				}
				if tc.Kind == "edit" {
					var r *mcp.CallToolResult
					r, e = a.editTool(context.Background(), EditArgs{"project", "file.txt", in.Edits})
					if e == nil {
						written, _ := os.ReadFile(filepath.Join(root, "file.txt"))
						got = map[string]any{"text": resultText(r), "details": r.Meta["details"], "written": string(written)}
					}
				}
				if tc.Kind == "write" {
					var text string
					text, e = a.writeFile(WriteArgs{"project", "nested/file.txt", in.Content})
					if e == nil {
						written, _ := os.ReadFile(filepath.Join(root, "nested/file.txt"))
						got = map[string]any{"text": text, "written": string(written)}
					}
				}
			}
			if tc.Error != "" {
				if e == nil || e.Error() != tc.Error {
					t.Fatalf("want error %q, got %v", tc.Error, e)
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			encoded, _ := json.Marshal(got)
			var actual, expected any
			_ = json.Unmarshal(encoded, &actual)
			_ = json.Unmarshal(tc.Result, &expected)
			if !reflect.DeepEqual(actual, expected) {
				t.Fatalf("Pi mismatch\nexpected: %s\nactual: %s", truncateFailure(tc.Result), truncateFailure(encoded))
			}
		})
	}
}
func truncateFailure(b []byte) string {
	if len(b) > 1000 {
		return string(b[:1000]) + "..."
	}
	return string(b)
}
func TestCompatibilityImagesAndAbsolutePaths(t *testing.T) {
	a := fixture(t)
	root := a.Store.Config().Workspaces[0].Path
	path := filepath.Join(root, "image.png")
	f, e := os.Create(path)
	if e != nil {
		t.Fatal(e)
	}
	img := image.NewNRGBA(image.Rect(0, 0, 2001, 2))
	img.Set(0, 0, color.NRGBA{255, 0, 0, 255})
	if e = png.Encode(f, img); e != nil {
		t.Fatal(e)
	}
	f.Close()
	r, e := a.readTool(context.Background(), ReadArgs{Workspace: "project", Path: path})
	if e != nil {
		t.Fatal(e)
	}
	if len(r.Content) != 2 {
		t.Fatal("missing MCP image attachment")
	}
	attachment, ok := r.Content[1].(*mcp.ImageContent)
	if !ok || len(attachment.Data) == 0 {
		t.Fatal("invalid image content")
	}
	if !strings.Contains(resultText(r), "displayed at 2000x2") {
		t.Fatal("image not resized like Pi", resultText(r))
	}
	if _, e = a.writeFile(WriteArgs{"project", filepath.Join(root, "absolute.txt"), "absolute"}); e != nil {
		t.Fatal(e)
	}
	if _, e = a.readFile(ReadArgs{Workspace: "project", Path: "@absolute.txt"}); e != nil {
		t.Fatal(e)
	}
}
func TestCompatibilityToolSchemasAndBatchEdit(t *testing.T) {
	a := fixture(t)
	r := publicRequest(a, "POST", "/mcp", a.Store.Secrets().Bearer, `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{}}`)
	var list struct {
		Result struct {
			Tools []struct {
				Name        string
				InputSchema struct {
					Properties map[string]any
					Required   []string
				}
			}
		}
	}
	if e := json.Unmarshal(r.Body.Bytes(), &list); e != nil {
		t.Fatal(e)
	}
	want := map[string][]string{"read": {"workspace", "path", "offset", "limit"}, "write": {"workspace", "path", "content"}, "edit": {"workspace", "path", "edits"}, "bash": {"workspace", "command", "timeout"}, "batch_write": {"workspace", "files"}}
	for _, tool := range list.Result.Tools {
		props := tool.InputSchema.Properties
		if len(props) != len(want[tool.Name]) {
			t.Fatal("unexpected tool parameters", tool.Name, props)
		}
		for _, p := range want[tool.Name] {
			if props[p] == nil {
				t.Fatal("missing parameter", tool.Name, p)
			}
		}
	}
	_, _ = a.writeFile(WriteArgs{"project", "batch.txt", "one\ntwo\nthree\n"})
	r = publicRequest(a, "POST", "/mcp", a.Store.Secrets().Bearer, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"edit","arguments":{"workspace":"project","path":"batch.txt","edits":[{"oldText":"one","newText":"1"},{"oldText":"three","newText":"3"}]}}}`)
	if !strings.Contains(r.Body.String(), "Successfully replaced 2 block(s)") {
		t.Fatalf("batch edit failed: %s", r.Body.String())
	}
	for _, args := range []string{`{"workspace":"project","path":"batch.txt","edits":{"oldText":"two","newText":"2"}}`, `{"workspace":"project","path":"batch.txt","edits":"[{\"oldText\":\"2\",\"newText\":\"two\"}]"}`, `{"workspace":"project","path":"batch.txt","oldText":"two","newText":"2"}`} {
		in, e := parseEditArgs(json.RawMessage(args))
		if e != nil {
			t.Fatal(e)
		}
		if _, e = a.editFile(in); e != nil {
			t.Fatal(e)
		}
	}
}
func TestCompatibilityBashStructuredAndFullOutput(t *testing.T) {
	a := fixture(t)
	result := make(chan *mcp.CallToolResult, 1)
	errs := make(chan error, 1)
	go func() {
		r, e := a.bashTool(context.Background(), BashArgs{Workspace: "project", Command: "printf begin; head -c 1200000 /dev/zero | tr '\\0' x; printf end; exit 7"})
		result <- r
		errs <- e
	}()
	deadline := time.Now().Add(3 * time.Second)
	for len(a.Approvals.List()) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	pending := a.Approvals.List()
	if len(pending) != 1 {
		t.Fatal("approval missing")
	}
	a.Approvals.Decide(pending[0].ID, true)
	r := <-result
	if e := <-errs; e != nil {
		t.Fatal(e)
	}
	if !r.IsError || !strings.HasSuffix(resultText(r), "Command exited with code 7") {
		t.Fatal("exit failure formatting")
	}
	s := r.StructuredContent.(map[string]any)
	if s["exit_code"] != 7 || s["truncated"] != true || !strings.Contains(s["output"].(string), "bytes omitted") {
		t.Fatal("structured output missing", s["exit_code"], s["truncated"])
	}
	path := s["full_output_path"].(string)
	data, e := os.ReadFile(path)
	if e != nil || len(data) != 1200008 || !strings.HasPrefix(string(data), "begin") || !strings.HasSuffix(string(data), "end") {
		t.Fatal("full output not preserved", len(data), e)
	}
	text, e := a.readFile(ReadArgs{Workspace: "project", Path: path})
	if e != nil || !strings.Contains(text, "exceeds 50.0KB") {
		t.Fatal("saved output must be accessible through read", e)
	}
}

func TestCompatibilityWindowsBashCommandTransport(t *testing.T) {
	command := "payload='" + strings.Repeat("x", 12000) + "';\nprintf '%s\\n' \"${#payload}\"\nprintf '%s' \"${PI_BASH_COMMAND:-unset}\""
	args, env := bashCommandArgs(command, true)
	cmd := exec.Command(DefaultConfig().BashPath, args...)
	cmd.Env = append(os.Environ(), env...)
	output, e := cmd.CombinedOutput()
	if e != nil || string(output) != "12000\nunset" {
		t.Fatalf("Windows command environment runner failed: %s %v", output, e)
	}
}

func TestCompatibilityBashDefaultAndFractionalTimeout(t *testing.T) {
	a := fixture(t)
	c := a.Store.Config()
	c.Timeout = 1
	if e := a.Store.Update(c); e != nil {
		t.Fatal(e)
	}
	result, item := pendingCommand(t, a, context.Background(), BashArgs{Workspace: "project", Command: "sleep 1.2; printf alive"})
	a.Approvals.Decide(item.ID, true)
	r := <-result
	if r.err != nil || r.text != "alive" {
		t.Fatal("legacy timeout changed Pi default", r.err)
	}
	result, item = pendingCommand(t, a, context.Background(), BashArgs{Workspace: "project", Command: "sleep 20", Timeout: number(.1)})
	start := time.Now()
	a.Approvals.Decide(item.ID, true)
	r = <-result
	if r.err == nil || !strings.Contains(r.err.Error(), "Command timed out after 0.1 seconds") || time.Since(start) > 3*time.Second {
		t.Fatal("fractional timeout not honored", r.err)
	}
	for _, input := range []string{`{"workspace":"project","path":"x","edits":[{"oldText":"a"}]}`, `{"workspace":"project","path":"x","edits":[{"oldText":"a","newText":null}]}`} {
		if _, e := parseEditArgs(json.RawMessage(input)); e == nil {
			t.Fatal("malformed edit accepted")
		}
	}
}

func TestCompatibilityUnicodeFullOutputBoundaries(t *testing.T) {
	r, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	out := newCommandOutput(r, r.Name())
	data := "X" + strings.Repeat("😀", 300001) + "Y"
	if _, err = out.Write([]byte(data)); err != nil {
		t.Fatal(err)
	}
	out.finish()
	full, truncated := out.fullOutput()
	if !truncated || strings.Contains(full, "�") || !strings.HasPrefix(full, "X") || !strings.HasSuffix(full, "Y") {
		t.Fatal("full output split a UTF-8 character")
	}
}
