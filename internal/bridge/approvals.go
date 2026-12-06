package bridge

import (
	"context"
	"errors"
	"sync"
	"time"
)

type Approval struct {
	ID        string    `json:"id"`
	Workspace string    `json:"workspace"`
	Cwd       string    `json:"cwd"`
	Command   string    `json:"command"`
	Expires   time.Time `json:"expires"`
	result    chan approvalDecision
}

type approvalDecision struct {
	allow bool
	err   error
}
type Approvals struct {
	mu      sync.Mutex
	pending map[string]*Approval
}

func (p *Approvals) Wait(ctx context.Context, in BashArgs) (bool, error) {
	v := &Approval{randomToken(), in.Workspace, ".", in.Command, time.Now().Add(2 * time.Minute), make(chan approvalDecision, 1)}
	p.mu.Lock()
	if p.pending == nil {
		p.pending = map[string]*Approval{}
	}
	if len(p.pending) >= 16 {
		p.mu.Unlock()
		return false, errors.New("等待确认的命令过多")
	}
	p.pending[v.ID] = v
	p.mu.Unlock()
	defer func() { p.mu.Lock(); delete(p.pending, v.ID); p.mu.Unlock() }()
	t := time.NewTimer(time.Until(v.Expires))
	defer t.Stop()
	select {
	case decision := <-v.result:
		return decision.allow, decision.err
	case <-ctx.Done():
		return false, ctx.Err()
	case <-t.C:
		return false, errors.New("两分钟内未确认命令，请在管理界面保持打开后重试")
	}
}
func (p *Approvals) List() []Approval {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := []Approval{}
	for _, v := range p.pending {
		if time.Now().Before(v.Expires) {
			out = append(out, *v)
		}
	}
	return out
}
func (p *Approvals) Decide(id string, allow bool) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	v, ok := p.pending[id]
	if !ok || time.Now().After(v.Expires) {
		return false
	}
	select {
	case v.result <- approvalDecision{allow: allow}:
		delete(p.pending, id)
		return true
	default:
		return false
	}
}

func (p *Approvals) InvalidateWorkspace(name string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, v := range p.pending {
		if v.Workspace != name {
			continue
		}
		select {
		case v.result <- approvalDecision{err: errors.New("工作区配置已变更，请重新发起命令")}:
			delete(p.pending, id)
		default:
		}
	}
}

func (a *App) invalidateChangedApprovals(old, current Config) {
	byName := map[string]Workspace{}
	for _, w := range current.Workspaces {
		byName[w.Name] = w
	}
	for _, w := range old.Workspaces {
		next, exists := byName[w.Name]
		if !exists || next != w || old.BashPath != current.BashPath {
			a.Approvals.InvalidateWorkspace(w.Name)
		}
	}
}

// Used only for tunnel diagnostics, not Pi command results.
type cappedOutput struct {
	mu        sync.Mutex
	b         []byte
	truncated bool
}

func (w *cappedOutput) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := len(p)
	remaining := maxOutput - len(w.b)
	if remaining > 0 {
		w.b = append(w.b, p[:min(remaining, n)]...)
	}
	if n > remaining {
		w.truncated = true
	}
	return n, nil
}
func (w *cappedOutput) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	s := string(w.b)
	if w.truncated {
		s += "\n[输出已截断]"
	}
	return s
}
