package bridge

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
)

const auditFileName = "audit.json"

// Even 200 maximally HTML-escaped error summaries fit inside this bound.
const maxAuditFileBytes = 4 * 1024 * 1024

type auditDiskState struct {
	Version int          `json:"version"`
	Entries []AuditEntry `json:"entries"`
}

// A damaged file is never silently replaced by an empty history. The service
// remains available, but reports that new entries are memory-only until fixed.
func (a *App) loadAudit() {
	a.auditMu.Lock()
	defer a.auditMu.Unlock()
	f, err := os.Open(filepath.Join(a.Store.Dir, auditFileName))
	if errors.Is(err, os.ErrNotExist) {
		return
	}
	if err != nil {
		a.auditReadFailure(err)
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		a.auditReadFailure(err)
		return
	}
	if !st.Mode().IsRegular() {
		a.auditReadFailure(errors.New("audit.json 不是普通文件"))
		return
	}
	b, err := io.ReadAll(io.LimitReader(f, maxAuditFileBytes+1))
	if err != nil {
		a.auditReadFailure(err)
		return
	}
	if len(b) > maxAuditFileBytes {
		a.auditReadFailure(errors.New("audit.json 超过允许大小"))
		return
	}
	var state auditDiskState
	if err = json.Unmarshal(b, &state); err != nil {
		a.auditReadFailure(err)
		return
	}
	if state.Version != 1 {
		a.auditReadFailure(errors.New("audit.json 格式版本不支持"))
		return
	}
	entries := state.Entries
	if len(entries) > 200 {
		entries = entries[len(entries)-200:]
	}
	clean := make([]AuditEntry, 0, len(entries))
	for _, entry := range entries {
		switch entry.Tool {
		case "read", "write", "edit", "bash", "batch_write":
		default:
			entry.Tool = "unknown"
		}
		entry.Workspace = a.auditWorkspaceLabel(entry.Workspace)
		if entry.Milliseconds < 0 {
			entry.Milliseconds = 0
		}
		if entry.Success {
			entry.Error = ""
		} else {
			entry.Error = a.safeAuditText(entry.Error, auditErrorBytes)
		}
		clean = append(clean, entry)
	}
	a.auditLog = clean
	// Loading is read-only. In particular, a second process which later fails
	// to bind the service ports must not overwrite the active process's file.
}
func (a *App) auditReadFailure(err error) {
	a.auditStorageBlocked = true
	a.auditStorageError = "读取调用记录失败，原 audit.json 已保留。新记录暂存在内存，请检查该文件后重启。\n" + a.safeAuditText(err.Error(), 320)
}

// Caller holds auditMu, serializing concurrent tools and their atomic snapshots.
func (a *App) persistAuditLocked() {
	if a.auditStorageBlocked {
		return
	}
	if err := saveJSON(filepath.Join(a.Store.Dir, auditFileName), auditDiskState{Version: 1, Entries: a.auditLog}); err != nil {
		a.auditStorageError = "调用记录保存失败，目前仅存在内存中；请检查配置目录权限或磁盘空间。\n" + a.safeAuditText(err.Error(), 320)
		return
	}
	a.auditStorageError = ""
}
