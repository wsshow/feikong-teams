package remotefiles

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	appremote "fkteams/internal/app/remote"
	"fkteams/internal/app/tools/ask"
	d "fkteams/internal/domain/remote"
	rt "fkteams/internal/ports/runtime"
	"fkteams/internal/runtime/pathguard"
)

type transferInput struct {
	WorkspaceID string `json:"workspace_id" jsonschema:"required"`
	RemotePath  string `json:"remote_path" jsonschema:"required"`
	LocalPath   string `json:"local_path" jsonschema:"description=本地工作空间内的相对路径,required"`
}
type transferResult struct {
	Completed    bool   `json:"completed"`
	Bytes        int    `json:"bytes"`
	ErrorMessage string `json:"error_message,omitempty"`
}

func transferTools(agent, localRoot string) []rt.ToolDefinition {
	upload := func(ctx context.Context, req *transferInput) (*transferResult, error) {
		c, _, err := appremote.DirectAccess(ctx, agent)
		if err != nil || req == nil {
			return &transferResult{ErrorMessage: "需要当前对话的远程连接"}, nil
		}
		root, name, err := openTransferRoot(localRoot, req.LocalPath)
		if err != nil {
			return &transferResult{ErrorMessage: "本地路径必须位于工作空间内"}, nil
		}
		defer root.Close()
		if err := pathguard.RejectRootSymlinkComponents(root, name); err != nil {
			return &transferResult{ErrorMessage: "本地文件不可读或含符号链接"}, nil
		}
		info, err := root.Lstat(name)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
			return &transferResult{ErrorMessage: "请选择不超过 1 MiB 的本地普通文本文件"}, nil
		}
		f, err := root.Open(name)
		if err != nil {
			return &transferResult{ErrorMessage: "本地文件打开失败"}, nil
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil || !st.Mode().IsRegular() || !os.SameFile(info, st) {
			return &transferResult{ErrorMessage: "本地文件已变更，请重试"}, nil
		}
		data, err := io.ReadAll(io.LimitReader(f, 1<<20+1))
		if err != nil || len(data) > 1<<20 || !utf8.Valid(data) || strings.IndexByte(string(data), 0) >= 0 {
			return &transferResult{ErrorMessage: "上传支持不超过 1 MiB 的 UTF-8 文本"}, nil
		}
		err = c.WriteAgentText(ctx, agent, req.WorkspaceID, req.RemotePath, string(data), "", func(ctx context.Context, w d.Workspace, grant bool) bool {
			question := fmt.Sprintf("将本地工作空间的 %q 上传到远程 %q（%s）的 %q，共 %d 字节？", req.LocalPath, w.ID, w.Root, req.RemotePath, len(data))
			if grant {
				return ask.ConfirmOnce(ctx, question+" 同时为你的账号开启该工作空间的文本编辑权限。", "开启编辑并上传")
			}
			return ask.ConfirmOnce(ctx, question, "上传此文件")
		})
		if err != nil {
			return &transferResult{ErrorMessage: writeError(err)}, nil
		}
		return &transferResult{Completed: true, Bytes: len(data)}, nil
	}
	download := func(ctx context.Context, req *transferInput) (*transferResult, error) {
		c, _, err := appremote.DirectAccess(ctx, agent)
		if err != nil || req == nil {
			return &transferResult{ErrorMessage: "需要当前对话的远程连接"}, nil
		}
		root, name, err := openTransferRoot(localRoot, req.LocalPath)
		if err != nil {
			return &transferResult{ErrorMessage: "本地路径必须位于工作空间内"}, nil
		}
		defer root.Close()
		if !ask.ConfirmOnce(ctx, fmt.Sprintf("将远程 %q 的 %q 下载为本地工作空间的 %q？", req.WorkspaceID, req.RemotePath, req.LocalPath), "下载此文件") {
			return &transferResult{ErrorMessage: "下载未获确认"}, nil
		}
		data, err := c.ReadAgentFile(ctx, agent, req.WorkspaceID, req.RemotePath, nil)
		if err != nil {
			return &transferResult{ErrorMessage: "无法从目标工作空间下载，文件须在 1 MiB 以内"}, nil
		}
		if err = publishDownload(ctx, root, name, data); err != nil {
			if errors.Is(err, fs.ErrExist) {
				return &transferResult{ErrorMessage: "本地目标已存在"}, nil
			}
			return &transferResult{ErrorMessage: "本地文件未能发布，请检查路径和目录权限"}, nil
		}
		return &transferResult{Completed: true, Bytes: len(data)}, nil
	}
	return []rt.ToolDefinition{
		{Name: "remote_upload", Description: "确认后把本地工作空间中至多 1 MiB 的 UTF-8 文件上传至远程工作空间的新路径。", Handler: upload},
		{Name: "remote_download", Description: "确认后下载至多 1 MiB 的远程文件到本地工作空间的新路径。", Handler: download},
	}
}

func openTransferRoot(dir, name string) (*os.Root, string, error) {
	if dir == "" || !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\:") {
		return nil, "", fs.ErrInvalid
	}
	local, err := filepath.Localize(name)
	if err != nil {
		return nil, "", err
	}
	root, err := os.OpenRoot(dir)
	return root, local, err
}

func publishDownload(ctx context.Context, root *os.Root, name string, data []byte) error {
	dir := filepath.Dir(name)
	if err := pathguard.RejectRootSymlinkComponents(root, dir); err != nil {
		return err
	}
	parent, err := root.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer parent.Close()
	tmp := ".fkteams-" + rand.Text()
	f, err := parent.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer parent.Remove(tmp)
	_, err = f.Write(data)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return parent.Link(tmp, filepath.Base(name))
}
