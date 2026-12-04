package remote

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"strings"

	"fkteams/internal/app/workspace"
	"fkteams/internal/domain/event"
	domain "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
)

// ErrPublishUnconfirmed 表示远程文件写入后未确认结果。
var ErrPublishUnconfirmed = errors.New("remote file publication unconfirmed")

// HostTransferLimit 限制从文件浏览页传输的单个文件大小。
const HostTransferLimit = 1 << 20

// HostFileSync 标识一对直连主机、绝对路径和用户确认的预览版本。
type HostFileSync struct {
	SourceHost string
	SourcePath string
	TargetHost string
	TargetPath string
	Version    string
}

// HostSyncPreview 描述当前可同步的文件及预期写入结果。
type HostSyncPreview struct {
	Version   string `json:"version"`
	Overwrite bool   `json:"overwrite"`
	Identical bool   `json:"identical"`
	Size      int    `json:"size"`
}

// UploadHostFile 在管理员当前 SSH 连接中新建文件，保留同名文件。
func (c *Catalog) UploadHostFile(ctx context.Context, host, name string, data []byte, valid func() bool) error {
	if len(data) > HostTransferLimit {
		return port.ErrFileTooLarge
	}
	rel, err := hostTransferPath(name)
	if err != nil {
		return err
	}
	chain := []domain.Principal{port.AdminAuditActor(ctx)}
	_, err = withTargetAccess(c, ctx, chain, host, event.ActionRemoteUpload, true, connectedServer, nil, func(ctx context.Context, t domain.ReadTarget, reader port.FileReader) (struct{}, error) {
		files := reader.(port.BrowserFiles)
		unlock, err := c.edits.Acquire(ctx, host+"/"+rel)
		if err != nil {
			return struct{}{}, err
		}
		defer unlock()
		return struct{}{}, files.CreateFile(ctx, t, rel, data, c.publishHostTransfer(ctx, valid))
	})
	return err
}

// SyncHostFile 预览或提交两台已连接主机之间的单文件同步。
func (c *Catalog) SyncHostFile(ctx context.Context, req HostFileSync, valid func() bool) (HostSyncPreview, error) {
	sourcePath, sourceErr := hostTransferPath(req.SourcePath)
	targetPath, targetErr := hostTransferPath(req.TargetPath)
	if sourceErr != nil || targetErr != nil || req.SourceHost == req.TargetHost {
		return HostSyncPreview{}, ErrInvalidPath
	}
	chain := []domain.Principal{port.AdminAuditActor(ctx)}
	action := event.ActionRemoteSync
	if req.Version != "" {
		action = event.ActionRemoteSyncApply
	}
	return withTargetAccess(c, ctx, chain, req.SourceHost, event.ActionRemoteReadFile, true, connectedServer, nil, func(ctx context.Context, source domain.ReadTarget, reader port.FileReader) (HostSyncPreview, error) {
		return withTargetAccess(c, ctx, chain, req.TargetHost, action, true, connectedServer, nil, func(ctx context.Context, target domain.ReadTarget, writer port.FileReader) (HostSyncPreview, error) {
			unlock, err := c.edits.Acquire(ctx, req.TargetHost+"/"+targetPath)
			if err != nil {
				return HostSyncPreview{}, err
			}
			defer unlock()
			content, err := reader.ReadFile(ctx, source, sourcePath)
			if err != nil {
				return HostSyncPreview{}, err
			}
			current, err := writer.ReadFile(ctx, target, targetPath)
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return HostSyncPreview{}, err
			}
			previousVersion := ""
			if err == nil {
				previousVersion = workspace.TextVersion(current)
			}
			sourceVersion := workspace.TextVersion(content)
			files := writer.(port.BrowserFiles)
			identity, err := json.Marshal(struct {
				Source, Target               domain.UploadTarget
				SourceVersion, TargetVersion string
			}{
				Source: reader.(port.BrowserFiles).UploadTarget(source, sourcePath), Target: files.UploadTarget(target, targetPath),
				SourceVersion: sourceVersion, TargetVersion: previousVersion,
			})
			if err != nil {
				return HostSyncPreview{}, err
			}
			result := HostSyncPreview{
				Version: workspace.TextVersion(identity), Size: len(content),
				Overwrite: previousVersion != "", Identical: previousVersion == sourceVersion,
			}
			if req.Version == "" {
				return result, nil
			}
			if req.Version != result.Version {
				return HostSyncPreview{}, workspace.ErrVersionConflict
			}
			if result.Identical {
				return result, nil
			}
			publish := c.publishHostTransfer(ctx, valid)
			if result.Overwrite {
				err = files.ReplaceFile(ctx, target, targetPath, previousVersion, content, publish)
			} else {
				err = files.CreateFile(ctx, target, targetPath, content, publish)
			}
			return result, err
		})
	})
}

func hostTransferPath(name string) (string, error) {
	rel, ok := strings.CutPrefix(name, "/")
	if !ok || !validFileName(rel) {
		return "", ErrInvalidPath
	}
	return rel, nil
}

func (c *Catalog) publishHostTransfer(ctx context.Context, valid func() bool) func(func() error) error {
	return func(publish func() error) error {
		c.mu.Lock()
		defer c.mu.Unlock()
		// 两条租约都绑定在此上下文上，断连或撤销会在同一把锁内取消。
		if err := context.Cause(ctx); err != nil {
			return err
		}
		if valid == nil || !valid() {
			return port.ErrDenied
		}
		if err := publish(); err != nil {
			return errors.Join(ErrPublishUnconfirmed, err)
		}
		return nil
	}
}
