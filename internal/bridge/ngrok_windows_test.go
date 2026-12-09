//go:build windows

package bridge

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// Run the actual PowerShell 5 launcher, with a synthetic app in a directory
// containing spaces and Chinese characters. No real app or browser is opened.
func TestLauncherWindowsPowerShell(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "启动 test")
	for _, name := range []string{"scripts", "dist", "cmd", "internal", "private"} {
		if err := os.MkdirAll(filepath.Join(dir, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(filepath.Join("..", "..", "scripts", "start.ps1"))
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "scripts", "start.ps1"), data, 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"go.mod", "go.sum"} {
		if err = os.WriteFile(filepath.Join(dir, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "dist", "webgemini.exe"), data, 0700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "started.txt")
	t.Setenv("WEBGEMINI_TEST_LAUNCHER", marker)
	t.Setenv("NGROK_AUTHTOKEN", "synthetic-script-token")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-ExecutionPolicy", "Bypass", "-File", filepath.Join(dir, "scripts", "start.ps1"), "-DataDirectory", filepath.Join(dir, "private"))
	cleanup, err := startProcess(cmd)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if err = cmd.Wait(); err != nil {
		t.Fatal("PowerShell launcher failed", err)
	}
	data, err = os.ReadFile(marker)
	if err != nil || string(data) != "started" {
		t.Fatal("PowerShell did not start app with expected arguments", err)
	}
}
