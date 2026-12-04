package remotefiles

import (
	"context"
	appremote "fkteams/internal/app/remote"
	domain "fkteams/internal/domain/remote"
	rt "fkteams/internal/ports/runtime"
	"golang.org/x/sync/errgroup"
)

type hostWorkspaces struct {
	HostID     string             `json:"host_id"`
	Connected  bool               `json:"connected,omitempty"`
	Workspaces []domain.Workspace `json:"workspaces,omitempty"`
}
type hostsResult struct {
	Hosts        []hostWorkspaces `json:"hosts,omitempty"`
	ErrorMessage string           `json:"error_message,omitempty"`
}
type capabilitiesResult struct {
	*domain.FileCapabilities
	ErrorMessage string `json:"error_message,omitempty"`
}
type manyInfoInput struct {
	HostIDs []string `json:"host_ids,omitempty" jsonschema:"description=1 至 16 个已连接的服务器 ID，与 workspace_ids 二选一"`
	Detail  string   `json:"detail,omitempty" jsonschema:"description=可选明细 system、metrics、processes 或 services"`
	IDs     []string `json:"workspace_ids,omitempty" jsonschema:"description=1 至 16 个共享工作空间 ID"`
}
type hostResult struct {
	HostID      string `json:"host_id,omitempty"`
	WorkspaceID string `json:"workspace_id,omitempty"`
	*infoResult
}
type manyInfoResult struct {
	Targets      []hostResult `json:"targets,omitempty"`
	ErrorMessage string       `json:"error_message,omitempty"`
}
type infoInput struct {
	HostID      string `json:"host_id,omitempty" jsonschema:"description=已连接的服务器 ID"`
	Detail      string `json:"detail,omitempty" jsonschema:"description=可选明细 system、metrics、processes 或 services"`
	WorkspaceID string `json:"workspace_id,omitempty" jsonschema:"description=已连接的工作空间 ID"`
}
type infoResult struct {
	*domain.HostInfo
	ErrorMessage string `json:"error_message,omitempty"`
}

func hostTools(agent string) []rt.ToolDefinition {
	info := func(ctx context.Context, req *infoInput) (*infoResult, error) {
		catalog, _, err := appremote.DirectAccess(ctx, agent)
		if err != nil || req == nil {
			return &infoResult{ErrorMessage: "需要当前浏览器的远程连接"}, nil
		}
		if (req.HostID == "") == (req.WorkspaceID == "") {
			return &infoResult{ErrorMessage: "请选择服务器或共享工作空间"}, nil
		}
		query := catalog.AgentHostInfo
		id := req.WorkspaceID
		if req.HostID != "" {
			query = catalog.ConnectedHostInfo
			id = req.HostID
		}
		result, err := query(ctx, agent, id, req.Detail)
		if err != nil {
			return &infoResult{ErrorMessage: "无法获取主机状态，请确认当前浏览器已连接目标工作空间且可读取目录"}, nil
		}
		return &infoResult{HostInfo: result}, nil
	}
	infoMany := func(ctx context.Context, req *manyInfoInput) (*manyInfoResult, error) {
		if req == nil || (len(req.HostIDs) == 0) == (len(req.IDs) == 0) {
			return &manyInfoResult{ErrorMessage: "请选择服务器列表或共享工作空间列表"}, nil
		}
		ids := req.IDs
		if len(req.HostIDs) > 0 {
			ids = req.HostIDs
		}
		if len(ids) > 16 {
			return &manyInfoResult{ErrorMessage: "请指定 1 至 16 个工作空间"}, nil
		}
		result := &manyInfoResult{Targets: make([]hostResult, len(ids))}
		group, ctx := errgroup.WithContext(ctx)
		group.SetLimit(4)
		for i, id := range ids {
			group.Go(func() error {
				target := infoInput{Detail: req.Detail}
				if len(req.HostIDs) > 0 {
					target.HostID = id
				} else {
					target.WorkspaceID = id
				}
				entry, err := info(ctx, &target)
				result.Targets[i] = hostResult{HostID: target.HostID, WorkspaceID: target.WorkspaceID, infoResult: entry}
				return err
			})
		}
		if err := group.Wait(); err != nil {
			return nil, err
		}
		return result, nil
	}
	hosts := func(ctx context.Context, _ *listInput) (*hostsResult, error) {
		items, err := appremote.AgentWorkspaces(ctx, agent)
		if err != nil {
			return &hostsResult{ErrorMessage: "无法读取可访问的主机"}, nil
		}
		result := &hostsResult{}
		indices := map[string]int{}
		for _, w := range items {
			i, ok := indices[w.HostID]
			if !ok {
				i = len(result.Hosts)
				indices[w.HostID] = i
				result.Hosts = append(result.Hosts, hostWorkspaces{HostID: w.HostID})
			}
			result.Hosts[i].Workspaces = append(result.Hosts[i].Workspaces, w)
		}
		for _, host := range appremote.AgentConnectedHosts(ctx, agent) {
			if idx, ok := indices[host]; ok {
				result.Hosts[idx].Connected = true
			} else {
				result.Hosts = append(result.Hosts, hostWorkspaces{HostID: host, Connected: true})
			}
		}
		return result, nil
	}
	capabilities := func(ctx context.Context, req *infoInput) (*capabilitiesResult, error) {
		c, _, err := appremote.DirectAccess(ctx, agent)
		if err != nil || req == nil {
			return &capabilitiesResult{ErrorMessage: "需要当前对话的工作空间"}, nil
		}
		if (req.HostID == "") == (req.WorkspaceID == "") {
			return &capabilitiesResult{ErrorMessage: "请指定一台服务器或一个共享工作空间"}, nil
		}
		query := c.AgentCapabilities
		id := req.WorkspaceID
		if req.HostID != "" {
			query = c.ConnectedHostCapabilities
			id = req.HostID
		}
		caps, err := query(ctx, agent, id)
		if err != nil {
			return &capabilitiesResult{ErrorMessage: "无法获取目标工作空间的能力，请检查连接"}, nil
		}
		return &capabilitiesResult{FileCapabilities: caps}, nil
	}
	return []rt.ToolDefinition{
		{Name: "remote_info", Description: "查询指定工作空间的 SSH 登录账号、运行时间和磁盘容量，可选操作系统、结构化负载和内存指标、进程或服务列表。缺少的字段表示远端未提供。", Handler: info},
		{Name: "remote_hosts", Description: "按服务器列出本回合可访问的工作空间和目标标识。", Handler: hosts},
		{Name: "remote_capabilities", Description: "探测 SSH 执行和已部署的构建模板，列出文件扩展、编辑权限、终端和转发能力。", Handler: capabilities},
		{Name: "remote_info_many", Description: "并发查询多个工作空间对应服务器的账号、磁盘及运行时间；按请求顺序分别返回结果和错误。", Handler: infoMany},
	}
}
