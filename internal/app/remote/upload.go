package remote

import (
	"context"
	"errors"
	"io/fs"
	"path"
	"regexp"
	"strings"

	"fkteams/internal/app/workspace"
	"fkteams/internal/domain/event"
	d "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
)

var uploadID = regexp.MustCompile(`^[A-Z2-7]{26,64}$`)

// 每步重新核对实际账号、登录租约、工作空间和写权。最终文件与暂存分块均独占创建。
func (c *Catalog) uploadAccess(ctx context.Context, agent, id, name, action string, apply func(context.Context, d.ReadTarget, port.BrowserFiles) error) error {
	owner, chain, err := DirectAccess(ctx, agent)
	if err != nil || owner != c || !ctx.Value(callerKey{}).(callerAccess).editOwner {
		return port.ErrDenied
	}
	_, err = withWorkspaceAccess(c, ctx, chain, id, action, validFileName(name) && !strings.HasPrefix(path.Base(name), ".fkteams-"), true, nil, func(ctx context.Context, t d.ReadTarget, reader port.FileReader) (struct{}, error) {
		files, ok := reader.(port.BrowserFiles)
		if !ok {
			return struct{}{}, ErrConnectFirst
		}
		allowed, err := c.store.CanEdit(ctx, id, chain[0].ID)
		if err != nil {
			return struct{}{}, err
		}
		if !allowed {
			return struct{}{}, ErrTextReadOnly
		}
		return struct{}{}, apply(ctx, t, files)
	})
	return err
}

// PrepareAgentUpload 确认目标尚不存在并将此次授权绑定到真实的登录账号和工作空间。
func (c *Catalog) PrepareAgentUpload(ctx context.Context, agent, id, name string, confirm func(context.Context, d.UploadTarget) bool) (target d.UploadTarget, err error) {
	err = c.uploadAccess(ctx, agent, id, name, event.ActionRemoteUploadPrepare, func(ctx context.Context, t d.ReadTarget, files port.BrowserFiles) error {
		if !files.FileCapabilities().AtomicCreate {
			return port.ErrAtomicCreateUnavailable
		}
		parent := path.Dir(name)
		if parent == "." {
			parent = ""
		}
		info, err := files.Stat(ctx, t, parent)
		if err != nil {
			return err
		}
		if !info.Directory {
			return ErrInvalidPath
		}
		if _, err := files.Stat(ctx, t, name); !errors.Is(err, fs.ErrNotExist) {
			if err == nil {
				return fs.ErrExist
			}
			return err
		}
		target = files.UploadTarget(t, name)
		if confirm == nil || !confirm(ctx, target) {
			return port.ErrDenied
		}
		return nil
	})
	return
}

func (c *Catalog) withUploadTarget(ctx context.Context, agent string, target d.UploadTarget, action string, op func(context.Context, d.ReadTarget, port.BrowserFiles) error) error {
	return c.uploadAccess(ctx, agent, target.Workspace.ID, target.Path, action, func(ctx context.Context, t d.ReadTarget, files port.BrowserFiles) error {
		if files.UploadTarget(t, target.Path) != target {
			return port.ErrDenied
		}
		return op(ctx, t, files)
	})
}

// CheckAgentUpload 续查记录前核对目标连接和当前权限。
func (c *Catalog) CheckAgentUpload(ctx context.Context, agent string, target d.UploadTarget) error {
	return c.withUploadTarget(ctx, agent, target, event.ActionRemoteUploadPrepare, func(context.Context, d.ReadTarget, port.BrowserFiles) error { return nil })
}

func (c *Catalog) publishWorkspaceChange(ctx context.Context, agent string, target d.ReadTarget, files port.BrowserFiles, action string, publish func() error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, chain, err := DirectAccess(ctx, agent)
	if err != nil {
		return err
	}
	if err := context.Cause(ctx); err != nil {
		return err
	}
	now, lease, err := c.fileTarget(ctx, target.Workspace.ID, chain, true)
	if err != nil || lease == nil || lease.files != files || now.Workspace != target.Workspace {
		return port.ErrDenied
	}
	ok, err := c.store.CanEdit(ctx, target.Workspace.ID, chain[0].ID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrTextReadOnly
	}
	if err := c.store.RecordAudit(ctx, d.AuditEntry{Action: action, Resource: target.Workspace.ID, Actors: chain, Outcome: "publishing"}); err != nil {
		return err
	}
	return publish()
}

// WriteAgentUploadPart 保存一个已核验的分块；重复请求核对已有内容。
func (c *Catalog) WriteAgentUploadPart(ctx context.Context, agent string, target d.UploadTarget, id string, index int, data []byte, hash string) error {
	if !uploadID.MatchString(id) || index < 0 || index >= d.MaxUploadParts || len(data) > 1<<20 || workspace.TextVersion(data) != hash {
		return errors.New("invalid upload block")
	}
	return c.withUploadTarget(ctx, agent, target, event.ActionRemoteUploadPart, func(ctx context.Context, t d.ReadTarget, files port.BrowserFiles) error {
		name := d.UploadPartPath(target.Path, id, index)
		err := files.CreateFile(ctx, t, name, data, func(publish func() error) error {
			return c.publishWorkspaceChange(ctx, agent, t, files, event.ActionRemoteUpload, publish)
		})
		if errors.Is(err, fs.ErrExist) {
			part, e := files.ReadFile(ctx, t, name)
			if e == nil && workspace.TextVersion(part) == hash {
				return nil
			}
			return errors.New("upload block mismatch")
		}
		return err
	})
}

// FinishAgentUpload 从远端分块校验并原子发布普通文件，同名文件保持原样。
func (c *Catalog) FinishAgentUpload(ctx context.Context, agent string, target d.UploadTarget, id string, hashes []string, size int64) error {
	if !uploadID.MatchString(id) || size < 0 || size > d.MaxUploadParts<<20 || int64(len(hashes)) != (size+(1<<20)-1)>>20 {
		return errors.New("invalid upload manifest")
	}
	return c.withUploadTarget(ctx, agent, target, event.ActionRemoteUploadPublish, func(ctx context.Context, t d.ReadTarget, files port.BrowserFiles) error {
		release, err := c.edits.Acquire(ctx, "publish")
		if err != nil {
			return err
		}
		defer release()
		data := make([]byte, 0, size)
		for i, hash := range hashes {
			if err := ctx.Err(); err != nil {
				return err
			}
			part, err := files.ReadFile(ctx, t, d.UploadPartPath(target.Path, id, i))
			if err != nil {
				return err
			}
			if int64(len(part)) != min(int64(1<<20), size-int64(len(data))) || workspace.TextVersion(part) != hash {
				return errors.New("upload block mismatch")
			}
			data = append(data, part...)
		}
		err = files.CreateFile(ctx, t, target.Path, data, func(publish func() error) error {
			return c.publishWorkspaceChange(ctx, agent, t, files, event.ActionRemoteUpload, publish)
		})
		if !errors.Is(err, fs.ErrExist) {
			return err
		}
		return verifyUpload(ctx, t, files, target.Path, hashes, size)
	})
}

func verifyUpload(ctx context.Context, t d.ReadTarget, files port.BrowserFiles, name string, hashes []string, size int64) error {
	block, err := files.ReadBlock(ctx, t, name, 0, 0)
	if err != nil {
		return err
	}
	if block.Snapshot.Size != size {
		return fs.ErrExist
	}
	initial := block.Snapshot
	for i, hash := range hashes {
		block, err = files.ReadBlock(ctx, t, name, int64(i)<<20, 1<<20)
		if err != nil {
			return err
		}
		if block.Snapshot != initial || workspace.TextVersion(block.Data) != hash {
			return fs.ErrExist
		}
	}
	return nil
}

// AgentUploadPublished 在不确定的发布之后核对目标，以便取消和重试返回正确终态。
func (c *Catalog) AgentUploadPublished(ctx context.Context, agent string, target d.UploadTarget, hashes []string, size int64) (bool, error) {
	err := c.withUploadTarget(ctx, agent, target, event.ActionRemoteUploadPublish, func(ctx context.Context, t d.ReadTarget, files port.BrowserFiles) error {
		return verifyUpload(ctx, t, files, target.Path, hashes, size)
	})
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrExist) {
		return false, nil
	}
	return err == nil, err
}

// CleanupAgentUpload 只移除由此次传输标识派生的暂存块。
func (c *Catalog) CleanupAgentUpload(ctx context.Context, agent string, target d.UploadTarget, id string, parts int) error {
	if !uploadID.MatchString(id) || parts < 0 || parts > d.MaxUploadParts {
		return errors.New("invalid upload cleanup")
	}
	return c.withUploadTarget(ctx, agent, target, event.ActionRemoteUploadCleanup, func(ctx context.Context, t d.ReadTarget, files port.BrowserFiles) error {
		for i := 0; i < parts; i++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := files.RemoveUploadPart(ctx, t, target.Path, id, i); err != nil {
				return err
			}
		}
		return nil
	})
}

// CreateAgentUpload 发布单次传输的小文件，使用与分块提交相同的授权边界。
func (c *Catalog) CreateAgentUpload(ctx context.Context, agent string, target d.UploadTarget, data []byte) error {
	if len(data) > 1<<20 {
		return port.ErrFileTooLarge
	}
	return c.withUploadTarget(ctx, agent, target, event.ActionRemoteUploadPublish, func(ctx context.Context, t d.ReadTarget, files port.BrowserFiles) error {
		return files.CreateFile(ctx, t, target.Path, data, func(publish func() error) error {
			return c.publishWorkspaceChange(ctx, agent, t, files, event.ActionRemoteUpload, publish)
		})
	})
}
