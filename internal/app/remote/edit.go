package remote

import (
	"context"
	"encoding/hex"
	"errors"
	"slices"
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
	hash, err := hex.DecodeString(version)
	if err != nil || len(hash) != 32 || hex.EncodeToString(hash) != version {
		return workspace.ErrInvalidVersion
	}
	if !validFileName(name) || len(content) > 1<<20 || !utf8.ValidString(content) {
		return ErrInvalidText
	}
	ctx, timeout := context.WithTimeout(ctx, 30*time.Second)
	defer timeout()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	chain := []domain.Principal{user}
	c.mu.Lock()
	target, lease, err := c.fileTarget(ctx, id, chain, true)
	writer, _ := c.reader.(port.TextWriter)
	if lease != nil {
		writer = lease.files
	}
	if err == nil && writer == nil {
		err = errors.New("workspace editor unavailable")
	}
	if err == nil {
		var granted bool
		granted, err = c.store.CanEdit(ctx, id, user.ID)
		if err == nil && !granted {
			err = port.ErrDenied
		}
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
	// 重叠工作空间及主机别名可能指向同一个文件。
	release, err := c.edits.Acquire(ctx, "publish")
	if err != nil {
		return context.Cause(ctx)
	}
	defer release()
	audit := func(auditCtx context.Context, outcome string) error {
		return c.store.RecordAudit(auditCtx, domain.AuditEntry{Action: event.ActionRemoteSaveText, Resource: id, Actors: chain, Outcome: outcome})
	}
	publishAttempted := false
	err = writer.ReplaceText(ctx, target, name, version, []byte(content), func(publish func() error) error {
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
	})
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
