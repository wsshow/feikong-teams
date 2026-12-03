package remotefiles

import (
	"context"
	appremote "fkteams/internal/app/remote"
	"fkteams/internal/app/tools/ask"
	"fkteams/internal/domain/event"
	domain "fkteams/internal/domain/remote"
	rt "fkteams/internal/ports/runtime"
	"fmt"
)

type submitInput struct {
	WorkspaceID string `json:"workspace_id" jsonschema:"required"`
	Path        string `json:"path" jsonschema:"required"`
	Version     string `json:"expected_version" jsonschema:"required"`
	Key         string `json:"request_key" jsonschema:"description=同一提交及重试使用相同的稳定标识,required"`
	Timeout     int    `json:"timeout,omitempty" jsonschema:"description=秒数，默认 15，范围 1 至 30"`
}
type jobResult struct {
	*appremote.AgentJobResult
	ErrorMessage string `json:"error_message,omitempty"`
}

func jobTools(agent string) []rt.ToolDefinition {
	var definitions []rt.ToolDefinition
	definitions = append(definitions, rt.ToolDefinition{Name: event.ActionRemoteTaskSubmit, Description: "提交持久文件版本核验作业。工作空间须配置独立的后台读取身份；相同提交键可安全重试。", Handler: func(ctx context.Context, req *submitInput) (*jobResult, error) {
		if req == nil {
			return &jobResult{ErrorMessage: "需要工作空间、文件、版本和提交标识"}, nil
		}
		timeout := req.Timeout
		if timeout == 0 {
			timeout = 15
		}
		spec := domain.CheckSpec{Workspace: req.WorkspaceID, Path: req.Path, Version: req.Version, Timeout: timeout}
		if !ask.ConfirmOnce(ctx, fmt.Sprintf("为 %q 中的 %q 提交后台版本核验？", req.WorkspaceID, req.Path), "提交核验") {
			return &jobResult{ErrorMessage: "核验未确认"}, nil
		}
		result, err := appremote.AgentJob(ctx, agent, event.ActionRemoteTaskSubmit, appremote.AgentJobRequest{WorkspaceID: req.WorkspaceID, Key: req.Key, Check: &spec})
		if err != nil {
			return &jobResult{ErrorMessage: "无法提交核验，请检查版本、提交键、后台读取身份及作业配额"}, nil
		}
		return &jobResult{AgentJobResult: result}, nil
	}})
	for _, spec := range []struct{ name, description string }{
		{event.ActionRemoteTaskList, "列出指定工作空间最近一百项文件版本核验作业。"},
		{event.ActionRemoteTaskGet, "用 workspace_id 和 job_id 获取核验作业当前状态。"},
		{event.ActionRemoteTaskOutput, "用 workspace_id、job_id 和 after 获取核验作业状态记录。"},
		{event.ActionRemoteTaskCancel, "经用户确认后取消指定工作空间中的核验作业。"},
	} {
		definitions = append(definitions, rt.ToolDefinition{Name: spec.name, Description: spec.description, Handler: func(ctx context.Context, req *appremote.AgentJobRequest) (*jobResult, error) {
			if req == nil {
				return &jobResult{ErrorMessage: "缺少工作空间或作业标识"}, nil
			}
			if spec.name == event.ActionRemoteTaskCancel && !ask.ConfirmOnce(ctx, fmt.Sprintf("取消工作空间 %q 的核验作业 %q？", req.WorkspaceID, req.JobID), "取消作业") {
				return &jobResult{ErrorMessage: "取消操作未确认"}, nil
			}
			result, err := appremote.AgentJob(ctx, agent, spec.name, *req)
			if err != nil {
				return &jobResult{ErrorMessage: "无法操作核验作业，请检查工作空间、归属及作业标识"}, nil
			}
			return &jobResult{AgentJobResult: result}, nil
		}})
	}

	return definitions
}
