package remotefiles

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"unicode/utf8"

	appremote "fkteams/internal/app/remote"
	"fkteams/internal/app/tools/ask"
	"fkteams/internal/app/workspace"
	"fkteams/internal/domain/event"
	d "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
	rt "fkteams/internal/ports/runtime"
)

type syncInput struct {
	SourceWorkspace string `json:"source_workspace" jsonschema:"required"`
	SourcePath      string `json:"source_path" jsonschema:"required"`
	TargetWorkspace string `json:"target_workspace" jsonschema:"required"`
	TargetPath      string `json:"target_path" jsonschema:"required"`
	Apply           bool   `json:"apply,omitempty" jsonschema:"description=默认只比较。提交须提供预览返回的双方版本"`
	SourceVersion   string `json:"source_version,omitempty"`
	TargetVersion   string `json:"target_version,omitempty"`
}
type syncResult struct {
	Change        string `json:"change,omitempty"`
	SourceVersion string `json:"source_version,omitempty"`
	TargetVersion string `json:"target_version,omitempty"`
	Bytes         int    `json:"bytes"`
	Applied       bool   `json:"applied"`
	ErrorMessage  string `json:"error_message,omitempty"`
}

func syncTool(agent string) rt.ToolDefinition {
	handler := func(ctx context.Context, req *syncInput) (*syncResult, error) {
		c, _, err := appremote.DirectAccess(ctx, agent)
		if err != nil || req == nil {
			return &syncResult{ErrorMessage: "需要明确的源和目标工作空间及路径"}, nil
		}
		source, err := c.ReadAgentFile(ctx, agent, req.SourceWorkspace, req.SourcePath, nil)
		if err != nil || !utf8.Valid(source) || bytes.IndexByte(source, 0) >= 0 {
			return &syncResult{ErrorMessage: "无法读取源文本，文件须在 1 MiB 以内"}, nil
		}
		target, err := c.ReadAgentFile(ctx, agent, req.TargetWorkspace, req.TargetPath, nil)
		result := &syncResult{Change: "update", SourceVersion: workspace.TextVersion(source), Bytes: len(source)}
		switch {
		case errors.Is(err, fs.ErrNotExist):
			result.Change = "create"
			result.TargetVersion = "missing"
		case err != nil || !utf8.Valid(target) || bytes.IndexByte(target, 0) >= 0:
			return &syncResult{ErrorMessage: "无法确定目标文本版本"}, nil
		default:
			result.TargetVersion = workspace.TextVersion(target)
			if result.TargetVersion == result.SourceVersion {
				result.Change = "unchanged"
			}
		}
		if !req.Apply {
			return result, nil
		}
		if req.SourceVersion != result.SourceVersion || req.TargetVersion != result.TargetVersion {
			result.ErrorMessage = "源或目标版本与预览不一致，请重新比较"
			return result, nil
		}
		if result.Change == "unchanged" {
			return result, nil
		}
		version := result.TargetVersion
		if result.Change == "create" {
			version = ""
		}
		err = c.CopyAgentText(ctx, agent, req.SourceWorkspace, req.SourcePath, result.SourceVersion, req.TargetWorkspace, req.TargetPath, version, func(ctx context.Context, w d.Workspace, grant bool) bool {
			question := fmt.Sprintf("将 %q 的 %q（%d 字节）同步到 %q 的 %q？", req.SourceWorkspace, req.SourcePath, len(source), w.ID, req.TargetPath)
			if grant {
				return ask.ConfirmOnce(ctx, question+" 同时开启目标工作空间的文本编辑权限。", "开启编辑并同步")
			}
			return ask.ConfirmOnce(ctx, question, "同步此文件")
		})
		result.ErrorMessage = writeError(err)
		result.Applied = err == nil
		return result, nil
	}
	return rt.ToolDefinition{Name: "remote_sync", Description: "在两个明确的工作空间之间比较并单向同步一个 UTF-8 文本文件。先预览源和目标版本，提交按版本确认。", Handler: handler}
}

type treeSyncResult struct {
	*appremote.TreeSyncResult
	ErrorMessage string `json:"error_message,omitempty"`
}

func syncTreeTool(agent string) rt.ToolDefinition {
	return rt.ToolDefinition{Name: event.ActionRemoteSyncTree, Description: "单向同步指定目录中的普通文件和空目录，保留目标独有文件。默认预览，提交时传回 version。最多 128 项，单文件 1 MiB，源文件合计 16 MiB。", Handler: func(ctx context.Context, req *appremote.TreeSyncRequest) (*treeSyncResult, error) {
		c, _, err := appremote.DirectAccess(ctx, agent)
		if err != nil || req == nil {
			return &treeSyncResult{ErrorMessage: "需要已连接的源与目标工作空间"}, nil
		}
		result, err := c.AgentSyncTree(ctx, agent, *req, func(ctx context.Context, entries []appremote.TreeSyncEntry) bool {
			var writes int
			for _, item := range entries {
				if item.Action != "unchanged" {
					writes++
				}
			}
			return ask.ConfirmOnce(ctx, fmt.Sprintf("将 %q 的目录 %q 同步到 %q 的 %q，按预览提交 %d 项变更？", req.SourceWorkspace, req.SourcePath, req.TargetWorkspace, req.TargetPath, writes), "应用目录同步")
		})
		if err != nil {
			msg := "无法同步目录，请核对路径、连接、目录是否重叠以及文件大小和数量"
			switch {
			case errors.Is(err, appremote.ErrTextReadOnly), errors.Is(err, port.ErrDenied), errors.Is(err, workspace.ErrVersionConflict):
				msg = writeError(err)
			case errors.Is(err, port.ErrFileTooLarge):
				msg = "超过同步大小上限"
			}
			return &treeSyncResult{ErrorMessage: msg}, nil
		}
		reply := &treeSyncResult{TreeSyncResult: result}
		if result.Failed != nil {
			reply.ErrorMessage = "同步中断，请检查失败路径并重新预览；之前确认的变更已保留"
		}
		return reply, nil
	}}
}
