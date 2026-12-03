package remotefiles

import (
	"bytes"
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
		f, info, err := openUploadSource(localRoot, req.LocalPath)
		if err != nil || info.Size() > blockSize {
			if f != nil {
				f.Close()
			}
			return &transferResult{ErrorMessage: "请选择工作空间内不超过 1 MiB 的普通文件，大文件可用 remote_upload_start"}, nil
		}
		defer f.Close()
		data, err := io.ReadAll(io.LimitReader(f, 1<<20+1))
		if err != nil || len(data) > blockSize || int64(len(data)) != info.Size() {
			return &transferResult{ErrorMessage: "本地文件已改变，请重试"}, nil
		}
		if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			target, err := c.PrepareAgentUpload(ctx, agent, req.WorkspaceID, req.RemotePath, func(ctx context.Context, t d.UploadTarget) bool {
				return ask.ConfirmOnce(ctx, fmt.Sprintf("将本地 %q（%d 字节）上传到 %q 的 %q？", req.LocalPath, len(data), t.Workspace.ID, t.Path), "上传此文件")
			})
			if err == nil {
				err = c.CreateAgentUpload(ctx, agent, target, data)
			}
			if err != nil {
				return &transferResult{ErrorMessage: writeError(err)}, nil
			}
			return &transferResult{Completed: true, Bytes: len(data)}, nil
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
		{Name: "remote_upload", Description: "确认后把本地工作空间中至多 1 MiB 的普通文件上传至远程工作空间的新路径。", Handler: upload},
		{Name: "remote_download", Description: "确认后下载至多 1 MiB 的远程文件到本地工作空间的新路径。", Handler: download},
	}
}

func openUploadSource(dir, name string) (*os.File, os.FileInfo, error) {
	root, local, err := openTransferRoot(dir, name)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	if err := pathguard.RejectRootSymlinkComponents(root, local); err != nil {
		return nil, nil, err
	}
	info, err := root.Lstat(local)
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fs.ErrInvalid
	}
	f, err := root.Open(local)
	if err != nil {
		return nil, nil, err
	}
	current, err := f.Stat()
	if err != nil || !os.SameFile(info, current) || !current.Mode().IsRegular() {
		f.Close()
		return nil, nil, fs.ErrInvalid
	}
	return f, current, nil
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
