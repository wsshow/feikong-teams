package remote

import (
	"context"
	"errors"

	"fkteams/internal/domain/event"
	domain "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
)

// AgentDiagnostic 在回合绑定的 SSH 连接上执行一条目录内的只读命令。
func (c *Catalog) AgentDiagnostic(ctx context.Context, agent, id, name string) (*domain.CommandResult, error) {
	return c.agentDiagnostic(ctx, agent, id, name, false)
}

// AgentHostDiagnostic 在已连接的主机上执行同一目录内的只读命令。
func (c *Catalog) AgentHostDiagnostic(ctx context.Context, agent, id, name string) (*domain.CommandResult, error) {
	return c.agentDiagnostic(ctx, agent, id, name, true)
}

func (c *Catalog) agentDiagnostic(ctx context.Context, agent, id, name string, host bool) (*domain.CommandResult, error) {
	catalog, chain, err := DirectAccess(ctx, agent)
	if err != nil || c != catalog {
		return nil, port.ErrDenied
	}
	command, ok := domain.DiagnosticCommand(name)
	if !ok {
		return nil, errors.New("unsupported diagnostic command")
	}
	return withTargetAccess(c, ctx, chain, id, event.ActionRemoteExec, true, interactiveScope(host), nil, func(ctx context.Context, t domain.ReadTarget, reader port.FileReader) (*domain.CommandResult, error) {
		files, ok := reader.(port.BrowserFiles)
		if !ok {
			return nil, ErrConnectFirst
		}
		return files.RunCommand(ctx, t, command)
	})
}

// ErrServiceUnconfirmed 表示派发后未取得可确认的执行结果。
var ErrServiceUnconfirmed = errors.New("remote service result unconfirmed")

// AgentServiceControl 将服务操作绑定到用户确认的主机、工作空间和本次租约。
func (c *Catalog) AgentServiceControl(ctx context.Context, agent, id, action, unit string, confirm func(context.Context, domain.Host) bool) (*domain.CommandResult, error) {
	command, ok := domain.ServiceCommand(action, unit)
	if !ok {
		return nil, errors.New("invalid service operation")
	}
	return c.manageService(ctx, agent, id, action, unit, command, confirm)
}

// AgentServiceSignal 将信号绑定到单个服务的主进程，避免使用可能被复用的 PID。
func (c *Catalog) AgentServiceSignal(ctx context.Context, agent, id, unit, signal string, confirm func(context.Context, domain.Host) bool) (*domain.CommandResult, error) {
	command, ok := domain.ServiceSignal(unit, signal)
	if !ok {
		return nil, errors.New("invalid process signal")
	}
	return c.manageService(ctx, agent, id, "signal-"+signal, unit, command, confirm)
}

func (c *Catalog) manageService(ctx context.Context, agent, id, action, unit string, command domain.ManagedCommand, confirm func(context.Context, domain.Host) bool) (*domain.CommandResult, error) {
	catalog, chain, err := DirectAccess(ctx, agent)
	if err != nil || c != catalog || !ctx.Value(callerKey{}).(callerAccess).editOwner || confirm == nil {
		return nil, port.ErrDenied
	}
	c.mu.Lock()
	original, lease, err := c.fileTarget(ctx, id, chain, true)
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if lease == nil {
		return nil, ErrConnectFirst
	}
	if !confirm(ctx, domain.Host{ID: original.Workspace.HostID, Address: original.Address}) {
		return nil, port.ErrDenied
	}
	dispatched := false
	result, err := withWorkspaceAccess(c, ctx, chain, id, event.ActionRemoteServiceControl, true, true, nil, func(ctx context.Context, target domain.ReadTarget, reader port.FileReader) (*domain.CommandResult, error) {
		if reader != lease.files || target.Workspace != original.Workspace || target.Address != original.Address {
			return nil, port.ErrDenied
		}
		if _, _, err := DirectAccess(ctx, agent); err != nil {
			return nil, err
		}
		record := domain.AuditEntry{Action: event.ActionRemoteServiceDispatch, Resource: id + "/" + action + "/" + unit, Actors: chain, Outcome: "dispatching"}
		if err := c.store.RecordAudit(ctx, record); err != nil {
			return nil, err
		}
		dispatched = true
		return lease.files.RunCommand(ctx, target, command)
	})
	if err != nil && dispatched {
		return nil, errors.Join(ErrServiceUnconfirmed, err)
	}
	return result, err
}
