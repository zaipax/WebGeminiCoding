package bridge

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func number(n float64) *float64 { return &n }

func TestFilesystemReadWriteEdit(t *testing.T) {
	a := fixture(t)
	if _, e := a.writeFile(WriteArgs{"project", "src/hello.txt", "hello\nworld\n"}); e != nil {
		t.Fatal(e)
	}
	out, e := a.readFile(ReadArgs{Workspace: "project", Path: "src/hello.txt", Offset: number(2), Limit: number(1)})
	if e != nil || !strings.Contains(out, "world") || strings.Contains(out, "2: world") {
		t.Fatalf("read: %q %v", out, e)
	}
	if _, e = a.editFile(EditArgs{"project", "src/hello.txt", []Edit{{"world", "Gemini"}}}); e != nil {
		t.Fatal(e)
	}
	if _, e = a.editFile(EditArgs{"project", "src/hello.txt", []Edit{{"missing", "x"}}}); e == nil {
		t.Fatal("absent match accepted")
	}
	if _, e = a.writeFile(WriteArgs{"project", "multiple.txt", "same same"}); e != nil {
		t.Fatal(e)
	}
	if _, e = a.editFile(EditArgs{"project", "multiple.txt", []Edit{{"same", "x"}}}); e == nil {
		t.Fatal("ambiguous match accepted")
	}
	b, e := os.ReadFile(filepath.Join(a.Store.Config().Workspaces[0].Path, "multiple.txt"))
	if e != nil || string(b) != "same same" {
		t.Fatal("ambiguous edit modified file")
	}
	out, e = a.readFile(ReadArgs{Workspace: "project", Path: "."})
	if e == nil {
		t.Fatalf("Pi read must reject directory: %q", out)
	}
	if _, e = a.writeFile(WriteArgs{"project", "big.txt", strings.Repeat("a", 3*1024*1024)}); e != nil {
		t.Fatal("Pi write must not impose the old 2 MiB limit", e)
	}
	if _, e = a.readFile(ReadArgs{Workspace: "project", Path: "src/hello.txt", Offset: number(999)}); e == nil {
		t.Fatal("invalid offset accepted")
	}
}
func TestFilesystemEscapes(t *testing.T) {
	a := fixture(t)
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret")
	if err := os.WriteFile(secret, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"../secret", "../../secret", "/etc/passwd", `C:/Windows/win.ini`, `C:\Windows\win.ini`, `//server/share/file`, `file:stream`} {
		t.Run(p, func(t *testing.T) {
			if _, e := a.readFile(ReadArgs{Workspace: "project", Path: p}); e == nil {
				t.Fatal("escape read accepted")
			}
			if _, e := a.writeFile(WriteArgs{"project", p, "changed"}); e == nil {
				t.Fatal("escape write accepted")
			}
		})
	}
	root := a.Store.Config().Workspaces[0].Path
	if e := os.Symlink(outside, filepath.Join(root, "escape")); e != nil {
		t.Skip("symlinks unavailable")
	}
	if _, e := a.readFile(ReadArgs{Workspace: "project", Path: "escape/secret"}); e == nil {
		t.Fatal("symlink read escaped")
	}
	if _, e := a.writeFile(WriteArgs{"project", "escape/new.txt", "changed"}); e == nil {
		t.Fatal("symlink write escaped")
	}
	if e := os.Symlink(secret, filepath.Join(root, "link")); e != nil {
		t.Fatal(e)
	}
	if _, e := a.editFile(EditArgs{"project", "link", []Edit{{"private", "changed"}}}); e == nil {
		t.Fatal("symlink edit escaped")
	}
	b, e := os.ReadFile(secret)
	if e != nil || string(b) != "private" {
		t.Fatal("outside file was changed")
	}
}
func TestFilesystemPermissionsAndBinary(t *testing.T) {
	a := fixture(t)
	c := a.Store.Config()
	c.Workspaces[0].Bash = "disabled"
	c.Workspaces[0].Write = false
	if e := a.Store.Update(c); e != nil {
		t.Fatal(e)
	}
	if _, e := a.writeFile(WriteArgs{"project", "x", "x"}); e == nil {
		t.Fatal("write permission bypassed")
	}
	if _, e := a.readFile(ReadArgs{Workspace: "unknown", Path: "."}); e == nil {
		t.Fatal("unknown workspace accepted")
	}
	p := filepath.Join(c.Workspaces[0].Path, "binary")
	if e := os.WriteFile(p, []byte{0, 255}, 0600); e != nil {
		t.Fatal(e)
	}
	if text, e := a.readFile(ReadArgs{Workspace: "project", Path: "binary"}); e != nil || !strings.Contains(text, "�") {
		t.Fatal("Pi text decoding must replace invalid UTF-8", e)
	}
	c.Workspaces[0].Read = false
	if e := a.Store.Update(c); e != nil {
		t.Fatal(e)
	}
	if _, e := a.readFile(ReadArgs{Workspace: "project", Path: "."}); e == nil {
		t.Fatal("read permission bypassed")
	}
}
