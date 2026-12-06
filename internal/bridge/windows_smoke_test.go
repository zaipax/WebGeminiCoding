//go:build windows

package bridge

import (
	"bytes"
	"context"
	"net/url"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Windows-specific smoke checks: validates Git Bash's
// launcher and Windows Job Objects using only synthetic commands in t.TempDir.
func TestWindowsNativeGitBash(t *testing.T) {
	a := fixture(t)
	root := a.Store.Config().Workspaces[0].Path
	file := filepath.Join(root, "native-path.txt")
	if _, e := a.writeFile(WriteArgs{"project", file, "native"}); e != nil {
		t.Fatal(e)
	}
	slash := filepath.ToSlash(file)
	drive := strings.ToLower(slash[:1])
	rest := slash[2:]
	fileURL := (&url.URL{Scheme: "file", Path: "/" + slash}).String()
	for _, candidate := range []string{file, slash, "/" + drive + rest, "/mnt/" + drive + rest, "/cygdrive/" + drive + rest, fileURL} {
		text, e := a.readFile(ReadArgs{Workspace: "project", Path: candidate})
		if e != nil || text != "native" {
			t.Fatalf("Windows path %q failed: %q %v", candidate, text, e)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	command := "payload='" + strings.Repeat("x", 12000) + "';\nprintf '%s\\n' \"${#payload}\"\nprintf '%s' \"${PI_BASH_COMMAND:-unset}\""
	args, env := bashCommandArgs(command, true)
	cmd := exec.CommandContext(ctx, DefaultConfig().BashPath, args...)
	cmd.Dir = t.TempDir()
	cmd.Env = append(bashEnvironment(), env...)
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	cleanup, err := startProcess(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if err = cmd.Wait(); err != nil || output.String() != "12000\nunset" {
		t.Fatalf("Git Bash launch: %q %v", output.String(), err)
	}
	short, stop := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer stop()
	args, env = bashCommandArgs("sleep 20 & wait", true)
	child := exec.CommandContext(short, DefaultConfig().BashPath, args...)
	child.Dir = t.TempDir()
	child.Env = append(bashEnvironment(), env...)
	start := time.Now()
	clean, err := startProcess(child)
	if err != nil {
		t.Fatal(err)
	}
	defer clean()
	err = child.Wait()
	if err == nil || short.Err() == nil || time.Since(start) > 4*time.Second {
		t.Fatal("Windows job timeout failed", err)
	}
}
