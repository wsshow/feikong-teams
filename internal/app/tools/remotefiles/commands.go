package remotefiles

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"fkteams/internal/app/config"
	"fkteams/internal/runtime/approval"

	appremote "fkteams/internal/app/remote"
	"fkteams/internal/app/tools/ask"
	"fkteams/internal/domain/event"
	domain "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
	rt "fkteams/internal/ports/runtime"
	"golang.org/x/sync/errgroup"
)

type execInput struct {
	WorkspaceIDs []string `json:"workspace_ids,omitempty" jsonschema:"description=共享工作空间 ID 列表，与 host_ids 二选一"`
	HostIDs      []string `json:"host_ids,omitempty" jsonschema:"description=已连接的服务器 ID 列表"`
	Commands     []string `json:"commands" jsonschema:"description=按执行顺序列出的完整诊断命令,required"`
}
type commandEntry struct {
	WorkspaceID string `json:"workspace_id,omitempty"`
	HostID      string `json:"host_id,omitempty"`
	Command     string `json:"command"`
	*domain.CommandResult
	ErrorMessage string `json:"error_message,omitempty"`
}
type outputResult struct {
	*domain.OutputPage
	ErrorMessage string `json:"error_message,omitempty"`
}

type execResult struct {
	Results      []commandEntry `json:"results,omitempty"`
	ErrorMessage string         `json:"error_message,omitempty"`
}
type serviceInput struct {
	WorkspaceID string `json:"workspace_id" jsonschema:"required"`
	Unit        string `json:"unit" jsonschema:"description=一个精确的 .service 单元名称,required"`
	Action      string `json:"action" jsonschema:"enum=start,enum=stop,enum=restart,enum=reload,enum=try-restart,required"`
}

type signalInput struct {
	WorkspaceID string `json:"workspace_id" jsonschema:"required"`
	Unit        string `json:"unit" jsonschema:"description=主进程所属的精确 systemd 服务名,required"`
	Signal      string `json:"signal" jsonschema:"enum=HUP,enum=TERM,enum=USR1,enum=USR2,required"`
}

func confirmServiceCommand(workspaceID string, cmd domain.ManagedCommand) func(context.Context, domain.Host) bool {
	return func(ctx context.Context, host domain.Host) bool {
		auto := config.Get().Tools.Approval.AutoApprove
		if slices.Contains(auto, approval.StoreCommand) || slices.Contains(auto, "all") {
			return true
		}
		return ask.ConfirmOnce(ctx, fmt.Sprintf("在服务器 %q（%s）、工作空间 %q 执行 %q？", host.ID, host.Address, workspaceID, cmd.Line()), "执行服务操作")
	}
}

func commandTools(agent string) []rt.ToolDefinition {
	commands := strings.Join(domain.DiagnosticCommands(), "、")
	run := func(ctx context.Context, req *execInput) (*execResult, error) {
		if req == nil || (len(req.HostIDs) == 0) == (len(req.WorkspaceIDs) == 0) {
			return &execResult{ErrorMessage: "请选择服务器列表或共享工作空间列表"}, nil
		}
		ids := req.WorkspaceIDs
		diag := (*appremote.Catalog).AgentDiagnostic
		if len(req.HostIDs) > 0 {
			ids = req.HostIDs
			diag = (*appremote.Catalog).AgentHostDiagnostic
		}
		if len(ids) > 16 || len(req.Commands) == 0 || len(req.Commands) > 16/len(ids) {
			return &execResult{ErrorMessage: "请指定工作空间和诊断命令，每次最多执行 16 项"}, nil
		}
		seen := make(map[string]bool)
		for _, id := range ids {
			if id == "" || seen[id] {
				return &execResult{ErrorMessage: "工作空间 ID 为空或重复"}, nil
			}
			seen[id] = true
		}
		for _, cmd := range req.Commands {
			if _, ok := domain.DiagnosticCommand(cmd); !ok {
				return &execResult{ErrorMessage: "支持的完整诊断命令为 " + commands}, nil
			}
		}
		c, _, err := appremote.DirectAccess(ctx, agent)
		if err != nil {
			return &execResult{ErrorMessage: "需要当前用户的远程连接"}, nil
		}
		result := &execResult{Results: make([]commandEntry, len(req.Commands)*len(ids))}
		var group errgroup.Group
		group.SetLimit(4)
		for i, id := range ids {
			group.Go(func() error {
				for j, cmd := range req.Commands {
					entry := commandEntry{WorkspaceID: id, Command: cmd}
					if len(req.HostIDs) > 0 {
						entry.HostID = id
						entry.WorkspaceID = ""
					}
					output, err := diag(c, ctx, agent, id, cmd)
					if err != nil {
						entry.ErrorMessage = commandError(err)
					} else {
						entry.CommandResult = output
					}
					result.Results[i*len(req.Commands)+j] = entry
				}
				return nil
			})
		}
		return result, group.Wait()
	}
	control := func(ctx context.Context, req *serviceInput) (*commandEntry, error) {
		c, _, err := appremote.DirectAccess(ctx, agent)
		if err != nil || req == nil {
			return &commandEntry{ErrorMessage: "需要当前网页登录和已连接的工作空间"}, nil
		}
		cmd, ok := domain.ServiceCommand(req.Action, req.Unit)
		if !ok {
			return &commandEntry{ErrorMessage: "请选择受支持的服务动作，并指定单个 .service 名称"}, nil
		}
		result := &commandEntry{WorkspaceID: req.WorkspaceID, Command: cmd.Line()}
		result.CommandResult, err = c.AgentServiceControl(ctx, agent, req.WorkspaceID, req.Action, req.Unit, confirmServiceCommand(req.WorkspaceID, cmd))
		if err != nil {
			result.ErrorMessage = commandError(err)
		}
		return result, nil
	}
	return []rt.ToolDefinition{
		{Name: event.ActionRemoteProcessSignal, Description: "经命令审批向指定 systemd 服务当前的主进程发送信号。", Handler: func(ctx context.Context, req *signalInput) (*commandEntry, error) {
			c, _, err := appremote.DirectAccess(ctx, agent)
			if err != nil || req == nil {
				return &commandEntry{ErrorMessage: "需要当前网页登录和已连接的工作空间"}, nil
			}
			cmd, ok := domain.ServiceSignal(req.Unit, req.Signal)
			if !ok {
				return &commandEntry{ErrorMessage: "请指定单个 .service 和允许的信号"}, nil
			}
			result := &commandEntry{WorkspaceID: req.WorkspaceID, Command: cmd.Line()}
			result.CommandResult, err = c.AgentServiceSignal(ctx, agent, req.WorkspaceID, req.Unit, req.Signal, confirmServiceCommand(req.WorkspaceID, cmd))
			if err != nil {
				result.ErrorMessage = commandError(err)
			}
			return result, nil
		}},
		{Name: event.ActionRemoteOutputRead, Description: "把上一页返回的 next_page 原样传入，续读同一次采集。使用相同的工作空间连接；快照过期或断开后需重新查询。", Handler: func(ctx context.Context, req *domain.OutputCursor) (*outputResult, error) {
			c, _, err := appremote.DirectAccess(ctx, agent)
			if err != nil || req == nil {
				return &outputResult{ErrorMessage: "需要当前回合的连接及上一页的 next_page"}, nil
			}
			page, err := c.AgentOutputPage(ctx, agent, *req)
			if err != nil {
				return &outputResult{ErrorMessage: "无法续读这份快照，请核对工作空间和连接。快照过期或被清理后，重新查询会得到新的结果。"}, nil
			}
			return &outputResult{OutputPage: page}, nil
		}},
		{Name: event.ActionRemoteExec, Description: "复用已登录 SSH 连接执行只读诊断，返回工作空间、退出码和有界输出。支持 " + commands + "。可指定多台主机，每台按顺序执行。", Handler: run},
		{Name: event.ActionRemoteServiceControl, Description: "根据命令审批设置，在指定服务器启动、停止、重启或重载一个 systemd 服务。try-restart 只重启已运行的服务。", Handler: control},
	}
}

func commandError(err error) string {
	switch {
	case errors.Is(err, appremote.ErrServiceUnconfirmed):
		return "服务操作已尝试派发，结果未确认。请先查询服务状态，再决定是否重试"
	case errors.Is(err, port.ErrDenied):
		return "此操作未获授权或未确认"
	case errors.Is(err, appremote.ErrConnectFirst):
		return "请连接指定工作空间后发起新的请求"
	case errors.Is(err, context.DeadlineExceeded):
		return "远程命令超时"
	case errors.Is(err, context.Canceled):
		return "远程命令已中断"
	default:
		return "未能取得远程执行结果，请检查连接和服务器是否支持 SSH exec"
	}
}
