package remote

import (
	"context"
	"errors"
	"fkteams/internal/app/config"
	"strings"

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
	build := domain.DiagnosticCommand
	if host && TerminalTask(ctx) {
		build = domain.SharedShellCommand
	}
	command, ok := build(name)
	if !ok {
		return nil, errors.New("unsupported diagnostic command")
	}
	return withTargetAccess(c, ctx, chain, id, event.ActionRemoteExec, true, interactiveScope(host), nil, func(ctx context.Context, t domain.ReadTarget, reader port.FileReader) (*domain.CommandResult, error) {
		files, ok := reader.(port.BrowserFiles)
		if !ok {
			return nil, ErrConnectFirst
		}
		return runRemoteCommand(ctx, files, t, command)
	})
}

// ErrServiceUnconfirmed 表示派发后未取得可确认的执行结果。
var ErrServiceUnconfirmed = errors.New("remote service result unconfirmed")

// ErrOperatorPower 表示整机电源操作只允许管理员本人执行。
var ErrOperatorPower = errors.New("host power operations require a manual operator")

// ErrServiceManual 表示管理员的规则要求亲自执行该服务操作。
var ErrServiceManual = errors.New("service operation reserved for manual execution")

// ServiceTarget 明确选择一台已连接的主机或一个已有共享目录。
type ServiceTarget struct {
	HostID      string `json:"host_id,omitempty" jsonschema:"description=已连接的服务器 ID，与 workspace_id 二选一"`
	WorkspaceID string `json:"workspace_id,omitempty" jsonschema:"description=共享工作空间 ID，与 host_id 二选一"`
}

// ServiceConfirmation 接收即将执行的规范命令及已经认证的服务器地址。
type ServiceConfirmation func(context.Context, domain.Host, domain.ManagedCommand) bool

// ServiceResult 包含按规范服务名实际派发的命令和远端输出。
type ServiceResult struct {
	Command string
	*domain.CommandResult
}

// AgentServiceControl 按远程服务规则对指定服务执行管理动作。
func (c *Catalog) AgentServiceControl(ctx context.Context, agent string, target ServiceTarget, action, unit string, confirm ServiceConfirmation) (*ServiceResult, error) {
	return c.manageService(ctx, agent, target, action, unit, func(name string) (domain.ManagedCommand, bool) { return domain.ServiceCommand(action, name) }, confirm)
}

// AgentServiceSignal 将信号发送给管理员本次确认的服务主进程。
func (c *Catalog) AgentServiceSignal(ctx context.Context, agent string, target ServiceTarget, unit, signal string, confirm ServiceConfirmation) (*ServiceResult, error) {
	return c.manageService(ctx, agent, target, "signal-"+signal, unit, func(name string) (domain.ManagedCommand, bool) { return domain.ServiceSignal(name, signal) }, confirm)
}

type serviceIdentity struct {
	host   domain.Host
	source port.BrowserFiles
	unit   string
}

// 读取 systemd 的 Id 属性，避免通过服务别名派发到受保护的单元。
func resolveService(ctx context.Context, target domain.ReadTarget, source port.FileReader, unit string) (serviceIdentity, error) {
	query, ok := domain.ServiceIdentityCommand(unit)
	if !ok {
		return serviceIdentity{}, port.ErrDenied
	}
	files, ok := source.(port.BrowserFiles)
	if !ok {
		return serviceIdentity{}, ErrConnectFirst
	}
	result, err := runRemoteCommand(ctx, files, target, query)
	if err != nil {
		return serviceIdentity{}, err
	}
	if result == nil || result.Truncated || result.ExitCode != 0 {
		return serviceIdentity{}, errors.New("service identity unavailable")
	}
	name := strings.TrimSpace(result.Output)
	if domain.OperatorPowerUnit(name) {
		return serviceIdentity{}, ErrOperatorPower
	}
	if _, ok := domain.ServiceIdentityCommand(name); !ok {
		return serviceIdentity{}, errors.New("invalid canonical service identity")
	}
	return serviceIdentity{host: domain.Host{ID: target.Workspace.HostID, Address: target.Address}, source: files, unit: name}, nil
}

func serviceDecision(host, requested, canonical, action string) domain.ServiceDecision {
	return domain.DecideService(config.Get().Tools.Approval.RemoteServiceRules, host, requested, canonical, action)
}

func authorizeService(ctx context.Context, decision domain.ServiceDecision, host domain.Host, cmd domain.ManagedCommand, confirm ServiceConfirmation) error {
	switch decision {
	case domain.ServiceDirect:
		return nil
	case domain.ServiceManual:
		return ErrServiceManual
	case domain.ServiceConfirm:
		if confirm != nil && confirm(ctx, host, cmd) {
			return nil
		}
	}
	return port.ErrDenied
}

func (c *Catalog) manageService(ctx context.Context, agent string, target ServiceTarget, action, unit string, build func(string) (domain.ManagedCommand, bool), confirm ServiceConfirmation) (*ServiceResult, error) {
	catalog, chain, err := DirectAccess(ctx, agent)
	if err != nil || c != catalog || !ctx.Value(callerKey{}).(callerAccess).editOwner || (target.HostID == "") == (target.WorkspaceID == "") {
		return nil, port.ErrDenied
	}
	if domain.OperatorPowerUnit(unit) {
		return nil, ErrOperatorPower
	}
	if _, ok := build(unit); !ok {
		return nil, errors.New("invalid service operation")
	}
	id := target.WorkspaceID
	if target.HostID != "" {
		id = target.HostID
	}
	scope := interactiveScope(target.HostID != "")
	original, err := withTargetAccess(c, ctx, chain, id, event.ActionRemoteServiceIdentity, true, scope, nil, func(ctx context.Context, t domain.ReadTarget, source port.FileReader) (serviceIdentity, error) {
		return resolveService(ctx, t, source, unit)
	})
	if err != nil {
		return nil, err
	}
	cmd, ok := build(original.unit)
	if !ok {
		return nil, port.ErrDenied
	}
	decision := func() domain.ServiceDecision {
		return serviceDecision(original.host.ID, unit, original.unit, action)
	}
	first := decision()
	if err := authorizeService(ctx, first, original.host, cmd, confirm); err != nil {
		return nil, err
	}
	dispatched := false
	result, err := withTargetAccess(c, ctx, chain, id, event.ActionRemoteServiceControl, true, scope, nil, func(ctx context.Context, t domain.ReadTarget, source port.FileReader) (*domain.CommandResult, error) {
		if source != original.source || t.Address != original.host.Address || t.Workspace.HostID != original.host.ID {
			return nil, port.ErrDenied
		}
		verified, err := resolveService(ctx, t, source, original.unit)
		if err != nil {
			return nil, err
		}
		if verified.unit != original.unit {
			return nil, port.ErrDenied
		}
		if _, _, err := DirectAccess(ctx, agent); err != nil {
			return nil, err
		}
		if current := decision(); current == domain.ServiceManual || current == domain.ServiceConfirm && first != domain.ServiceConfirm {
			return nil, port.ErrDenied
		}
		resource := id
		if target.HostID != "" {
			resource = "host:" + id
		}
		record := domain.AuditEntry{Action: event.ActionRemoteServiceDispatch, Resource: resource + "/" + action + "/" + original.unit, Actors: chain, Outcome: "dispatching"}
		if err := c.store.RecordAudit(ctx, record); err != nil {
			return nil, err
		}
		dispatched = true
		return runRemoteCommand(ctx, verified.source, t, cmd)
	})
	if err != nil && dispatched {
		return nil, errors.Join(ErrServiceUnconfirmed, err)
	}
	if err != nil {
		return nil, err
	}
	return &ServiceResult{Command: cmd.Line(), CommandResult: result}, nil
}

func runRemoteCommand(ctx context.Context, files port.BrowserFiles, target domain.ReadTarget, command domain.ManagedCommand) (*domain.CommandResult, error) {
	a, _ := ctx.Value(callerKey{}).(callerAccess)
	if t := a.terminal; t != nil {
		t.mu.Lock()
		shell := t.shell
		valid := !t.info.Ended && t.info.Host == target.Workspace.HostID && t.info.Task == a.terminalTaskID && a.valid()
		t.mu.Unlock()
		if !valid {
			return nil, port.ErrDenied
		}
		return shell.RunManaged(ctx, target.Workspace, command)
	}
	return files.RunCommand(ctx, target, command)
}
