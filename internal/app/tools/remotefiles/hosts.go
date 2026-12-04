package remotefiles

import (
	"context"
	appremote "fkteams/internal/app/remote"
	domain "fkteams/internal/domain/remote"
	rt "fkteams/internal/ports/runtime"
	"golang.org/x/sync/errgroup"
)

type hostRef struct {
	HostID    string `json:"host_id"`
	Connected bool   `json:"connected"`
}
type hostsResult struct {
	Hosts        []hostRef `json:"hosts,omitempty"`
	ErrorMessage string    `json:"error_message,omitempty"`
}
type capabilitiesResult struct {
	*domain.FileCapabilities
	ErrorMessage string `json:"error_message,omitempty"`
}
type manyInfoInput struct {
	HostIDs []string `json:"host_ids" jsonschema:"description=1 至 16 个已连接的服务器 ID,required"`
	Detail  string   `json:"detail,omitempty" jsonschema:"description=可选明细 system、metrics、processes 或 services"`
}
type hostResult struct {
	HostID string `json:"host_id,omitempty"`
	*infoResult
}
type manyInfoResult struct {
	Targets      []hostResult `json:"targets,omitempty"`
	ErrorMessage string       `json:"error_message,omitempty"`
}
type infoInput struct {
	HostID string `json:"host_id" jsonschema:"description=已连接的服务器 ID,required"`
	Detail string `json:"detail,omitempty" jsonschema:"description=可选明细 system、metrics、processes 或 services"`
}
type infoResult struct {
	*domain.HostInfo
	ErrorMessage string `json:"error_message,omitempty"`
}

func hostTools(agent string) []rt.ToolDefinition {
	info := func(ctx context.Context, req *infoInput) (*infoResult, error) {
		catalog, _, err := appremote.DirectAccess(ctx, agent)
		if err != nil || req == nil {
			return &infoResult{ErrorMessage: "需要有效的远程连接"}, nil
		}
		result, err := catalog.ConnectedHostInfo(ctx, agent, req.HostID, req.Detail)
		if err != nil {
			return &infoResult{ErrorMessage: "无法获取主机状态，请检查 SSH 连接"}, nil
		}
		return &infoResult{HostInfo: result}, nil
	}
	infoMany := func(ctx context.Context, req *manyInfoInput) (*manyInfoResult, error) {
		if req == nil || len(req.HostIDs) == 0 || len(req.HostIDs) > 16 {
			return &manyInfoResult{ErrorMessage: "请指定 1 至 16 个已连接服务器"}, nil
		}
		ids := req.HostIDs
		result := &manyInfoResult{Targets: make([]hostResult, len(ids))}
		group, ctx := errgroup.WithContext(ctx)
		group.SetLimit(4)
		for i, id := range ids {
			group.Go(func() error {
				entry, err := info(ctx, &infoInput{HostID: id, Detail: req.Detail})
				result.Targets[i] = hostResult{HostID: id, infoResult: entry}
				return err
			})
		}
		if err := group.Wait(); err != nil {
			return nil, err
		}
		return result, nil
	}
	hosts := func(ctx context.Context, _ *listInput) (*hostsResult, error) {
		if _, _, err := appremote.DirectAccess(ctx, agent); err != nil {
			return &hostsResult{ErrorMessage: "无法读取可访问的主机"}, nil
		}
		result := &hostsResult{}
		for _, host := range appremote.AgentConnectedHosts(ctx, agent) {
			result.Hosts = append(result.Hosts, hostRef{HostID: host, Connected: true})
		}

		return result, nil
	}
	capabilities := func(ctx context.Context, req *infoInput) (*capabilitiesResult, error) {
		c, _, err := appremote.DirectAccess(ctx, agent)
		if err != nil || req == nil {
			return &capabilitiesResult{ErrorMessage: "需要当前对话已连接的服务器"}, nil
		}
		data, err := c.ConnectedHostCapabilities(ctx, agent, req.HostID)
		if err != nil {
			return &capabilitiesResult{ErrorMessage: "无法获取目标服务器的能力，请检查连接"}, nil
		}
		return &capabilitiesResult{FileCapabilities: data}, nil
	}
	return []rt.ToolDefinition{
		{Name: "remote_info", Description: "查询指定服务器的 SSH 登录账号、运行时间和磁盘容量，可选操作系统、结构化负载和内存指标、进程或服务列表。缺少的字段表示远端未提供。", Handler: info},
		{Name: "remote_hosts", Description: "列出本回合已连接的服务器。", Handler: hosts},
		{Name: "remote_capabilities", Description: "探测已连接服务器的 SSH 执行、文件扩展、终端和转发能力。", Handler: capabilities},
		{Name: "remote_info_many", Description: "并发查询多台已连接服务器的账号、磁盘及运行时间；按请求顺序分别返回结果和错误。", Handler: infoMany},
	}
}
