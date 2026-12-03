package remote

import (
	"context"
	"encoding/hex"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"fkteams/internal/app/workspace"
	"fkteams/internal/domain/event"
	domain "fkteams/internal/domain/remote"

	port "fkteams/internal/ports/remote"
)

// ErrInvalidText 表示编辑请求的文本、大小或路径不符合约束。
var ErrInvalidText = errors.New("invalid workspace text")

// ErrPublishUnconfirmed 表示远端可能已经执行了替换，需要重新读取核对。
var ErrPublishUnconfirmed = errors.New("remote text replacement unconfirmed")

// SetEditGrant 仅向已拥有读取权限的 Web 用户授予交互编辑权限。
func (c *Catalog) SetEditGrant(ctx context.Context, id, user string, allow bool) error {
	p := domain.Principal{Kind: "user", ID: user}
	if !validPrincipal(p) || !resourceID.MatchString(id) {
		return ErrInvalidGrant
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.store.SetEditGrant(ctx, id, user, allow); err != nil {
		return err
	}
	if !allow {
		for r := range c.active {
			if r.edit && r.workspace == id && slices.Contains(r.chain, p) {
				r.cancel(port.ErrDenied)
			}
		}
	}
	return nil
}

// SaveBrowserText 提交交互式编辑，在最终替换前核对会话及授权。
func (c *Catalog) SaveBrowserText(ctx context.Context, user domain.Principal, id, name, version, content string, sessionValid func() bool) error {
	if user.Kind != "user" || !validPrincipal(user) || !resourceID.MatchString(id) || sessionValid == nil || !sessionValid() {
		return port.ErrDenied
	}
	if !validTextVersion(version) {
		return workspace.ErrInvalidVersion
	}
	return c.writeText(ctx, []domain.Principal{user}, id, name, content, version, sessionValid, nil)
}

// ErrTextReadOnly 表示用户可访问工作空间，但尚未开通文本写权限。
var ErrTextReadOnly = errors.New("workspace text write permission required")

func validTextVersion(version string) bool {
	hash, err := hex.DecodeString(version)
	return err == nil && len(hash) == 32 && hex.EncodeToString(hash) == version
}

// WriteAgentText 将一次已确认的新建或按版本更新操作绑定到实际调用智能体和当前浏览器。
func (c *Catalog) WriteAgentText(ctx context.Context, agent, id, name, content, version string, confirm func(context.Context, domain.Workspace, bool) bool) error {
	if version != "" && !validTextVersion(version) {
		return workspace.ErrInvalidVersion
	}
	catalog, chain, err := DirectAccess(ctx, agent)
	if err != nil || catalog != c {
		return port.ErrDenied
	}
	if !resourceID.MatchString(id) || strings.ContainsRune(content, 0) {
		return ErrInvalidText
	}
	if confirm == nil {
		return port.ErrDenied
	}
	return c.writeText(ctx, chain, id, name, content, version, ctx.Value(callerKey{}).(callerAccess).valid, confirm)
}

// CopyAgentText 在源工作空间授权保持有效期间，将已核对版本的快照提交到目标工作空间。
func (c *Catalog) CopyAgentText(ctx context.Context, agent, sourceID, sourcePath, sourceVersion, targetID, targetPath, targetVersion string, confirm func(context.Context, domain.Workspace, bool) bool) error {
	catalog, chain, err := DirectAccess(ctx, agent)
	if err != nil || catalog != c {
		return port.ErrDenied
	}
	_, err = withWorkspaceAccess(c, ctx, chain, sourceID, event.ActionRemoteSync, validFileName(sourcePath), true, nil, func(ctx context.Context, t domain.ReadTarget, reader port.FileReader) (struct{}, error) {
		source, err := reader.ReadFile(ctx, t, sourcePath)
		if err != nil {
			return struct{}{}, err
		}
		if workspace.TextVersion(source) != sourceVersion {
			return struct{}{}, workspace.ErrVersionConflict
		}
		return struct{}{}, c.WriteAgentText(ctx, agent, targetID, targetPath, string(source), targetVersion, confirm)
	})
	return err
}

func (c *Catalog) writeText(ctx context.Context, chain []domain.Principal, id, name, content, version string, sessionValid func() bool, confirm func(context.Context, domain.Workspace, bool) bool) error {
	if !validFileName(name) || len(content) > 1<<20 || !utf8.ValidString(content) {
		return ErrInvalidText
	}
	create := version == ""
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	c.mu.Lock()
	target, lease, err := c.fileTarget(ctx, id, chain, true)
	writer, _ := c.reader.(port.TextWriter)
	if lease != nil {
		writer = lease.files
	}
	if err == nil && confirm != nil && lease == nil {
		err = ErrConnectFirst
	}
	if err == nil && writer == nil {
		err = errors.New("workspace editor unavailable")
	}
	var canEdit bool
	if err == nil {
		canEdit, err = c.store.CanEdit(ctx, id, chain[0].ID)
	}
	access, _ := ctx.Value(callerKey{}).(callerAccess)
	if err == nil && !canEdit && (confirm == nil || !access.editOwner) {
		err = errors.Join(port.ErrDenied, ErrTextReadOnly)
	}
	if err == nil && len(c.active) >= 32 {
		err = ErrReadCapacity
	}
	if err != nil {
		c.mu.Unlock()
		return err
	}
	op := &fileRead{browser: lease, edit: true, route: target.RouteID, prefix: target.Prefix, credential: target.Profile.CredentialID, workspace: id, host: target.Workspace.HostID, chain: chain, cancel: cancel}
	c.active[op] = struct{}{}
	c.mu.Unlock()
	defer func() { c.mu.Lock(); delete(c.active, op); c.mu.Unlock() }()
	if confirm != nil {
		if !confirm(ctx, target.Workspace, !canEdit) {
			return port.ErrDenied
		}
		if !canEdit {
			// 在原权限和连接仍有效时处理所有者对本工作空间的明确授权。
			c.mu.Lock()
			err = context.Cause(ctx)
			if err == nil && !sessionValid() {
				err = port.ErrDenied
			}
			if err == nil {
				err = c.store.SetEditGrant(port.WithAdminAuditActor(ctx, chain[0]), id, chain[0].ID, true)
			}
			c.mu.Unlock()
			if err != nil {
				return err
			}
		}
	}
	ctx, timeout := context.WithTimeout(ctx, 30*time.Second)
	defer timeout()
	// 重叠工作空间及主机别名可能指向同一个文件。
	release, err := c.edits.Acquire(ctx, "publish")
	if err != nil {
		return context.Cause(ctx)
	}
	defer release()
	action := event.ActionRemoteSaveText
	if create {
		action = event.ActionRemoteCreateText
	}
	audit := func(auditCtx context.Context, outcome string) error {
		return c.store.RecordAudit(auditCtx, domain.AuditEntry{Action: action, Resource: id, Actors: chain, Outcome: outcome})
	}
	publishAttempted := false
	authorize := func(publish func() error) error {
		c.mu.Lock()
		defer c.mu.Unlock()
		if err := context.Cause(ctx); err != nil {
			return err
		}
		if !sessionValid() {
			return port.ErrDenied
		}
		if err := audit(ctx, "publishing"); err != nil {
			return err
		}
		publishAttempted = true
		return publish()
	}
	if create {
		err = lease.files.CreateText(ctx, target, name, []byte(content), authorize)
	} else {
		err = writer.ReplaceText(ctx, target, name, version, []byte(content), authorize)
	}
	if err != nil && context.Cause(ctx) != nil {
		err = context.Cause(ctx)
	}
	final, done := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer done()
	outcome := readOutcome(err)
	if publishAttempted && err != nil {
		outcome = "unconfirmed"
		err = errors.Join(ErrPublishUnconfirmed, err)
	}
	return errors.Join(err, audit(final, outcome))
}

// CanEditText 查询当前 Web 用户的独立编辑授权。
func (c *Catalog) CanEditText(ctx context.Context, user domain.Principal, id string) (bool, error) {
	if user.Kind != "user" || !validPrincipal(user) || !resourceID.MatchString(id) {
		return false, port.ErrDenied
	}
	return c.store.CanEdit(ctx, id, user.ID)
}
