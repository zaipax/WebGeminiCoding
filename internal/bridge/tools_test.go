package bridge

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type bashResult struct {
	text string
	err  error
}

func pendingCommand(t *testing.T, a *App, ctx context.Context, in BashArgs) (<-chan bashResult, Approval) {
	t.Helper()
	result := make(chan bashResult, 1)
	go func() { text, err := a.bash(ctx, in); result <- bashResult{text, err} }()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		items := a.Approvals.List()
		if len(items) > 0 {
			return result, items[0]
		}
		select {
		case r := <-result:
			t.Fatalf("command returned before approval: %v", r.err)
		default:
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("approval did not appear")
	return nil, Approval{}
}
func TestToolsBashApprovalAndDenial(t *testing.T) {
	a := fixture(t)
	root := a.Store.Config().Workspaces[0].Path
	result, item := pendingCommand(t, a, context.Background(), BashArgs{Workspace: "project", Command: "printf approved > result.txt; printf 'hello'"})
	if _, e := os.Stat(filepath.Join(root, "result.txt")); !os.IsNotExist(e) {
		t.Fatal("command ran before approval")
	}
	if !a.Approvals.Decide(item.ID, true) || a.Approvals.Decide(item.ID, true) {
		t.Fatal("approval must be single-use")
	}
	r := <-result
	if r.err != nil || r.text != "hello" {
		t.Fatalf("bash: %q %v", r.text, r.err)
	}
	result, item = pendingCommand(t, a, context.Background(), BashArgs{Workspace: "project", Command: "touch denied.txt"})
	a.Approvals.Decide(item.ID, false)
	r = <-result
	if r.err == nil {
		t.Fatal("denied command ran")
	}
	if _, e := os.Stat(filepath.Join(root, "denied.txt")); !os.IsNotExist(e) {
		t.Fatal("denied command wrote file")
	}
}
func TestToolsBashCancellationAndRevokedPermission(t *testing.T) {
	a := fixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	result, _ := pendingCommand(t, a, ctx, BashArgs{Workspace: "project", Command: "echo never"})
	cancel()
	if r := <-result; r.err == nil {
		t.Fatal("canceled command accepted")
	}
	if len(a.Approvals.List()) != 0 {
		t.Fatal("canceled approval retained")
	}
	result, item := pendingCommand(t, a, context.Background(), BashArgs{Workspace: "project", Command: "echo never"})
	c := a.Store.Config()
	c.Workspaces[0].Bash = "disabled"
	if e := a.Store.Update(c); e != nil {
		t.Fatal(e)
	}
	a.Approvals.Decide(item.ID, true)
	if r := <-result; r.err == nil {
		t.Fatal("revoked bash permission bypassed")
	}
}
func TestToolsBashTimeoutOutputAndEnvironment(t *testing.T) {
	a := fixture(t)
	t.Setenv("PI_COMPAT_ENV_TEST", "inherited")
	for _, tc := range []struct {
		command  string
		timeout  int
		wantErr  bool
		contains string
	}{{"printf '%s' \"${PI_COMPAT_ENV_TEST:-unset}\"", 0, false, "inherited"}, {"printf before-error; exit 7", 0, true, "before-error"}, {"sleep 15 & wait", 1, true, ""}, {"head -c 100000 /dev/zero | tr '\\0' 'x'", 0, false, "Full output:"}} {
		var timeout *float64
		if tc.timeout != 0 {
			timeout = number(float64(tc.timeout))
		}
		result, item := pendingCommand(t, a, context.Background(), BashArgs{Workspace: "project", Command: tc.command, Timeout: timeout})
		start := time.Now()
		a.Approvals.Decide(item.ID, true)
		r := <-result
		if (r.err != nil) != tc.wantErr || !strings.Contains(r.text, tc.contains) {
			t.Fatalf("%s: %q %v", tc.command, r.text, r.err)
		}
		if tc.timeout == 1 && time.Since(start) > 5*time.Second {
			t.Fatal("timeout did not terminate process tree")
		}
		if len(r.text) > maxOutput+100 {
			t.Fatal("uncapped command output")
		}
	}
	if _, e := a.bash(context.Background(), BashArgs{Workspace: "project", Command: "pwd", Timeout: number(0)}); e == nil {
		t.Fatal("explicit zero timeout accepted")
	}
}
