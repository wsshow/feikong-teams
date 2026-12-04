package remotefiles

import (
	"context"
	"errors"
	"fmt"
	"strings"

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
	appremote.ServiceTarget
	Unit   string `json:"unit" jsonschema:"description=一个精确的 .service 单元名称,required"`
	Action string `json:"action" jsonschema:"enum=start,enum=stop,enum=restart,enum=reload,enum=try-restart,required"`
}

type signalInput struct {
	appremote.ServiceTarget
	Unit   string `json:"unit" jsonschema:"description=主进程所属的精确 systemd 服务名,required"`
	Signal string `json:"signal" jsonschema:"enum=HUP,enum=TERM,enum=USR1,enum=USR2,required"`
}

func confirmServiceChange(ctx context.Context, host domain.Host, cmd domain.ManagedCommand) bool {
	return ask.ConfirmOnce(ctx, fmt.Sprintf("在服务器 %q（%s）执行 %q？", host.ID, host.Address, cmd.Line()), "执行服务操作")
}
func serviceEntry(target appremote.ServiceTarget, result *appremote.ServiceResult, err error) *commandEntry {
	entry := &commandEntry{HostID: target.HostID, WorkspaceID: target.WorkspaceID}
	if err != nil {
		entry.ErrorMessage = commandError(err)
		return entry
	}
	entry.Command = result.Command
	entry.CommandResult = result.CommandResult
	return entry
}

func commandTools(agent string) []rt.ToolDefinition {
	commands := strings.Join(domain.DiagnosticCommands(), "、") + "，以及 systemctl is-active/is-enabled/is-failed <服务名>"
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
			return &commandEntry{ErrorMessage: "需要已连接的工作空间"}, nil
		}
		result, err := c.AgentServiceControl(ctx, agent, req.ServiceTarget, req.Action, req.Unit, confirmServiceChange)
		return serviceEntry(req.ServiceTarget, result, err), nil
	}
	return []rt.ToolDefinition{
		{Name: event.ActionRemoteProcessSignal, Description: "向指定 systemd 服务当前的主进程发送信号。", Handler: func(ctx context.Context, req *signalInput) (*commandEntry, error) {
			c, _, err := appremote.DirectAccess(ctx, agent)
			if err != nil || req == nil {
				return &commandEntry{ErrorMessage: "需要已连接的工作空间"}, nil
			}
			result, err := c.AgentServiceSignal(ctx, agent, req.ServiceTarget, req.Unit, req.Signal, confirmServiceChange)
			return serviceEntry(req.ServiceTarget, result, err), nil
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
			if appremote.TerminalTask(ctx) && page.NextPage != nil {
				page.NextTool = "remote_terminal"
			}
			return &outputResult{OutputPage: page}, nil
		}},
		{Name: event.ActionRemoteTerminalRun, Description: "在当前 Shell 执行命令，返回退出码和输出。可用多行、管道与条件判断组合相关步骤。", Handler: func(ctx context.Context, req *struct {
			Command string `json:"command" jsonschema:"description=完整 Shell 命令文本,required"`
		}) (*commandEntry, error) {
			c, _, err := appremote.DirectAccess(ctx, agent)
			if err != nil || !appremote.TerminalTask(ctx) || req == nil {
				return &commandEntry{ErrorMessage: "当前会话没有可用的终端"}, nil
			}
			output, err := c.RequestTerminalCommand(ctx, agent, req.Command)
			if err != nil {
				return &commandEntry{ErrorMessage: commandError(err)}, nil
			}
			if output.NextPage != nil {
				output.NextTool = "remote_terminal"
			}
			return &commandEntry{CommandResult: output}, nil
		}},
		{Name: event.ActionRemoteExec, Description: "复用已登录 SSH 连接执行只读诊断，返回工作空间、退出码和有界输出。支持 " + commands + "。可指定多台主机，每台按顺序执行。", Handler: run},
		{Name: event.ActionRemoteServiceControl, Description: "按远程服务规则，在指定服务器启动、停止、重启或重载单个 systemd 服务。选择 host_id 或 workspace_id。try-restart 只重启已运行的服务。", Handler: control},
	}
}

func commandError(err error) string {
	switch {
	case errors.Is(err, appremote.ErrReviewCommand):
		return "请输入可完整显示的 Shell 命令（最多 4096 字节）"
	case errors.Is(err, appremote.ErrReviewPending):
		return "当前终端已有命令待处理，请等待该命令完成"
	case errors.Is(err, appremote.ErrReviewRejected):
		return "命令已被拒绝，未执行。"
	case errors.Is(err, port.ErrUnsafeTerminalCommand):
		return "命令因风险被拒绝，未执行"
	case errors.Is(err, port.ErrTerminalBusy):
		return "当前 Shell 正忙，命令未执行"
	case errors.Is(err, appremote.ErrOperatorPower):
		return "此工具不支持整机电源操作"
	case errors.Is(err, appremote.ErrServiceManual):
		return "当前服务不允许执行此操作"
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
