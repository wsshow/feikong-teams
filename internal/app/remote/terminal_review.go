package remote

import (
	"context"
	"crypto/rand"
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"fkteams/internal/app/config"
	"fkteams/internal/domain/event"
	d "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
	"fkteams/internal/runtime/approval"
)

// TerminalProposal 是待管理员确认的一条不可变命令，ID 仅可消费一次。
type TerminalProposal struct {
	ID      string `json:"id"`
	Command string `json:"command"`
}

var (
	// ErrReviewCommand 表示命令无法在审批界面中如实展示。
	ErrReviewCommand = errors.New("invalid terminal command")
	// ErrReviewPending 表示同一终端已有待处理命令。
	ErrReviewPending = errors.New("another terminal command is pending")
	// ErrReviewRejected 表示管理员显式拒绝执行。
	ErrReviewRejected = errors.New("terminal command declined")
)

func validReviewCommand(line string) bool {
	return len(line) <= 4096 && strings.TrimSpace(line) != "" && utf8.ValidString(line) &&
		strings.IndexFunc(line, func(r rune) bool { return r != '\n' && !unicode.IsPrint(r) }) < 0
}

// 调用方持有终端锁。丢弃旧回合的待确认项，同时唤醒等待者。
func (t *Terminal) clearProposalLocked() {
	if t.info.Proposal != nil {
		t.decision <- false
		t.info.Proposal = nil
	}
	t.decision = nil
}

// DecideCommand 接受来自原终端所有者的一次决定，仅派发服务端保存的原文。
func (t *Terminal) DecideCommand(id string, execute bool) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.info.Ended || t.info.Control == "" || t.info.Task == "" || t.info.Proposal == nil || t.info.Proposal.ID != id {
		return port.ErrDenied
	}
	t.info.Proposal = nil
	t.decision <- execute
	t.notify()
	return nil
}

// 终端按原文派发。只接受目录内的单行诊断，避免把换行当作参数分隔符授权。
func autoApproveTerminalCommand(line string, policy config.ToolApprovalSettings) bool {
	if policy.AutoApproveTerminal {
		return true
	}
	if !policy.AutoApproves(approval.StoreCommand) || strings.Join(strings.Fields(line), " ") != line {
		return false
	}
	_, ok := d.DiagnosticCommand(line)
	return ok
}

// RequestTerminalCommand 在原始任务和 PTY 上取得命令授权，派发前再次检查租约。
func (c *Catalog) RequestTerminalCommand(ctx context.Context, agent, line string) (*d.CommandResult, error) {
	if !validReviewCommand(line) {
		return nil, ErrReviewCommand
	}
	catalog, chain, err := DirectAccess(ctx, agent)
	a, _ := ctx.Value(callerKey{}).(callerAccess)
	t := a.terminal
	if err != nil || catalog != c || !a.editOwner || t == nil {
		return nil, port.ErrDenied
	}
	t.mu.Lock()
	if t.info.Ended || t.info.Task != a.terminalTaskID || t.info.Control == "" || ctx.Err() != nil {
		t.mu.Unlock()
		return nil, port.ErrDenied
	}
	if t.decision != nil {
		t.mu.Unlock()
		return nil, ErrReviewPending
	}
	if !t.shell.Ready() {
		t.mu.Unlock()
		return nil, port.ErrTerminalBusy
	}
	host := t.info.Host
	decision := make(chan bool, 1)
	t.decision = decision
	if autoApproveTerminalCommand(line, config.Get().Tools.Approval) {
		decision <- true
	} else {
		t.info.Proposal = &TerminalProposal{ID: rand.Text(), Command: line}
		t.notify()
	}
	t.mu.Unlock()
	defer func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.decision == decision {
			t.decision = nil
			t.info.Proposal = nil
			t.notify()
		}
	}()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case allow := <-decision:
		if !allow {
			return nil, ErrReviewRejected
		}
	}
	return withTargetAccess(c, ctx, chain, host, event.ActionRemoteTerminalRun, true, connectedServer, nil, func(ctx context.Context, target d.ReadTarget, _ port.FileReader) (*d.CommandResult, error) {
		t.mu.Lock()
		allowed := !t.info.Ended && t.info.Control != "" && t.info.Task == a.terminalTaskID && t.decision == decision && a.valid()
		shell := t.shell
		t.mu.Unlock()
		if !allowed {
			return nil, port.ErrDenied
		}
		return shell.RunApproved(ctx, target.Workspace, line)
	})
}
