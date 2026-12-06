package bridge

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestToolsBashAllowIsPerWorkspace(t *testing.T) {
	a := fixture(t)
	c := a.Store.Config()
	c.Workspaces[0].Bash = BashAllow
	c.Workspaces = append(c.Workspaces, Workspace{Name: "blocked", Path: t.TempDir(), Read: true, Write: true, Bash: BashDisabled}, Workspace{Name: "prompted", Path: t.TempDir(), Read: true, Write: true, Bash: BashApprove})
	if err := a.Store.Update(c); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	text, err := a.bash(ctx, BashArgs{Workspace: "project", Command: "printf allowed > allowed.txt; printf allow-output"})
	if err != nil || text != "allow-output" || len(a.Approvals.List()) != 0 {
		t.Fatal("allow policy must run without a prompt", text, err)
	}
	if b, e := os.ReadFile(filepath.Join(c.Workspaces[0].Path, "allowed.txt")); e != nil || string(b) != "allowed" {
		t.Fatal("allowed command did not run")
	}
	if _, err = a.bash(ctx, BashArgs{Workspace: "blocked", Command: "printf denied > denied.txt"}); err == nil || len(a.Approvals.List()) != 0 {
		t.Fatal("disabled policy accepted a command")
	}
	if _, err = os.Stat(filepath.Join(c.Workspaces[1].Path, "denied.txt")); !os.IsNotExist(err) {
		t.Fatal("disabled workspace was modified")
	}
	result, item := pendingCommand(t, a, context.Background(), BashArgs{Workspace: "prompted", Command: "printf unexpected > denied.txt"})
	if _, err = os.Stat(filepath.Join(c.Workspaces[2].Path, "denied.txt")); !os.IsNotExist(err) {
		t.Fatal("ask command ran before approval")
	}
	a.Approvals.Decide(item.ID, false)
	if r := <-result; r.err == nil {
		t.Fatal("ask policy ignored denial")
	}
}

func TestToolsBashPolicyChangeInvalidatesPendingRequest(t *testing.T) {
	a := fixture(t)
	result, item := pendingCommand(t, a, context.Background(), BashArgs{Workspace: "project", Command: "printf old > old-request.txt"})
	c := a.Store.Config()
	c.Workspaces[0].Bash = BashAllow
	body, _ := json.Marshal(c)
	w := adminRequest(a, "PUT", "/api/config", a.Store.Secrets().Admin, string(body))
	if w.Code != 200 {
		t.Fatalf("policy update: %d %s", w.Code, w.Body.String())
	}
	select {
	case r := <-result:
		if r.err == nil || !strings.Contains(r.err.Error(), "配置已变更") {
			t.Fatal("pending request not invalidated", r.err)
		}
	case <-time.After(time.Second):
		t.Fatal("old approval remained pending")
	}
	if len(a.Approvals.List()) != 0 || a.Approvals.Decide(item.ID, true) {
		t.Fatal("invalidated request can still be approved")
	}
	if _, err := os.Stat(filepath.Join(c.Workspaces[0].Path, "old-request.txt")); !os.IsNotExist(err) {
		t.Fatal("policy change automatically ran an old request")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	text, err := a.bash(ctx, BashArgs{Workspace: "project", Command: "printf new-policy"})
	if err != nil || text != "new-policy" {
		t.Fatal("new allow policy did not apply", text, err)
	}
}

func TestToolsBashInvalidRuntimePolicyFailsClosed(t *testing.T) {
	a := fixture(t)
	a.Store.mu.Lock()
	a.Store.cfg.Workspaces[0].Bash = "unknown"
	a.Store.mu.Unlock()
	if _, err := a.bash(context.Background(), BashArgs{Workspace: "project", Command: "printf unexpected > invalid-policy.txt"}); err == nil {
		t.Fatal("unknown policy executed")
	}
	if len(a.Approvals.List()) != 0 {
		t.Fatal("unknown policy should not prompt")
	}
}
