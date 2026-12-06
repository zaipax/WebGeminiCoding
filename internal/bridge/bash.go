// Pi command/result behavior adapted under the MIT license; see third_party/pi/LICENSE.
package bridge

import (
	"context"
	"errors"
	"fmt"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"math"
	"os"
	"os/exec"
	"runtime"
	"time"
)

type BashArgs struct {
	Workspace string   `json:"workspace" jsonschema:"Configured workspace name."`
	Command   string   `json:"command" jsonschema:"Shell command to execute."`
	Timeout   *float64 `json:"timeout,omitempty" jsonschema:"Timeout in seconds (optional, no default timeout)."`
}

func (a *App) bash(ctx context.Context, in BashArgs) (string, error) {
	r, err := a.bashTool(ctx, in)
	if err != nil {
		return "", err
	}
	text := resultText(r)
	if r.IsError {
		return text, errors.New(text)
	}
	return text, nil
}
func (a *App) bashTool(ctx context.Context, in BashArgs) (*mcp.CallToolResult, error) {
	if in.Timeout != nil && (!finite(*in.Timeout) || *in.Timeout <= 0) {
		return nil, errors.New("Invalid timeout: must be a finite number of seconds")
	}
	if in.Timeout != nil && *in.Timeout > 2147483.647 {
		return nil, errors.New("Invalid timeout: maximum is 2147483.647 seconds")
	}
	w, err := a.workspace(in.Workspace, "bash")
	if err != nil {
		return nil, err
	}
	cfg := a.Store.Config()
	root, _, err := openWorkspace(w, ".")
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if w.Bash == BashApprove {
		ok, err := a.Approvals.Wait(ctx, in)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, errors.New("用户拒绝执行命令")
		}
	}
	current, err := a.workspace(in.Workspace, "bash")
	if err != nil {
		return nil, err
	}
	if current != w || a.Store.Config().BashPath != cfg.BashPath {
		return nil, errors.New("权限或 Bash 配置已变化，请重新发起命令")
	}
	if in.Timeout != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(*in.Timeout*float64(time.Second)))
		defer cancel()
	}
	args, extraEnv := bashCommandArgs(in.Command, runtime.GOOS == "windows")
	cmd := exec.CommandContext(ctx, cfg.BashPath, args...)
	cmd.Dir = w.Path
	cmd.Env = append(bashEnvironment(), extraEnv...)
	out := newCommandOutput(root, w.Path)
	stderr := &diagnosticBuffer{}
	cmd.Stdout = out
	cmd.Stderr = diagnosticStderr{target: out, capture: stderr}
	start := time.Now()
	cleanup, err := startProcess(cmd)
	if err != nil {
		out.finish()
		reason := "无法启动 Git Bash，请检查程序路径。\n" + err.Error()
		if ctx.Err() != nil {
			reason = "命令已取消。"
			if errors.Is(ctx.Err(), context.DeadlineExceeded) && in.Timeout != nil {
				reason = fmt.Sprintf("命令超时（%g 秒）。", *in.Timeout)
			}
		}
		noteAuditFailure(ctx, reason)
		return nil, fmt.Errorf("Could not start Git Bash: %w", err)
	}
	defer cleanup()
	waitErr := cmd.Wait()
	out.finish()
	text, details := out.modelOutput()
	if ctx.Err() != nil {
		status := "Command aborted"
		auditStatus := "命令已取消。"
		if errors.Is(ctx.Err(), context.DeadlineExceeded) && in.Timeout != nil {
			status = fmt.Sprintf("Command timed out after %g seconds", *in.Timeout)
			auditStatus = fmt.Sprintf("命令超时（%g 秒）。", *in.Timeout)
		}
		if text == "(no output)" {
			text = ""
		}
		if text != "" {
			text += "\n\n"
		}
		noteAuditFailure(ctx, bashAuditReason(auditStatus, stderr.String()))
		return nil, errors.New(text + status)
	}
	code := 0
	if cmd.ProcessState != nil {
		code = processExitCode(cmd.ProcessState)
	}
	if waitErr != nil && code == 0 {
		return nil, waitErr
	}
	full, truncated := out.fullOutput()
	structured := map[string]any{"output": full, "truncated": truncated, "exit_code": code, "wall_time_seconds": math.Round(time.Since(start).Seconds()*10) / 10}
	if truncated {
		if out.filePath != "" {
			structured["full_output_path"] = out.filePath
		} else if out.fileError != "" {
			structured["full_output_error"] = out.fileError
		}
	}
	if code != 0 {
		text += fmt.Sprintf("\n\nCommand exited with code %d", code)
		noteAuditFailure(ctx, bashAuditReason(fmt.Sprintf("命令执行失败（退出码 %d）。", code), stderr.String()))
	}
	result := textResult(text)
	result.IsError = code != 0
	result.StructuredContent = structured
	setDetails(result, details)
	return result, nil
}

func bashCommandArgs(command string, windows bool) ([]string, []string) {
	if windows {
		return []string{"-c", `: "${PI_BASH_COMMAND?pi: the command was not passed in PI_BASH_COMMAND}"; eval -- "unset PI_BASH_COMMAND; $PI_BASH_COMMAND"`}, []string{"PI_BASH_COMMAND=" + command}
	}
	return []string{"-c", command}, nil
}
func finite(n float64) bool { return !math.IsNaN(n) && !math.IsInf(n, 0) }
func bashEnvironment() []string {
	return os.Environ()
}
