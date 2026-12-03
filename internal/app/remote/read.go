package remote

import (
	"context"
	"encoding/base64"
	"errors"
	"fkteams/internal/domain/event"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"time"
	"unicode"

	domain "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
)

type fileRead struct {
	edit                               bool
	workspace, host, credential, route string
	prefix                             []domain.RouteNodeFacts
	chain                              []domain.Principal
	cancel                             context.CancelCauseFunc
}

// ErrReadCapacity 表示实例的并发读取名额已满。
var ErrReadCapacity = errors.New("remote read capacity reached")

// ErrInvalidPath 表示目标不是有效的相对文件路径。
var ErrInvalidPath = errors.New("invalid workspace-relative file path")

func validFingerprint(fp string) bool {
	raw, ok := strings.CutPrefix(fp, "SHA256:")
	digest, err := base64.RawStdEncoding.Strict().DecodeString(raw)
	return ok && err == nil && len(digest) == 32 && base64.RawStdEncoding.EncodeToString(digest) == raw
}

func validLoginName(name string) bool {
	return name != "" && len(name) <= 255 && strings.TrimSpace(name) == name && strings.IndexFunc(name, unicode.IsControl) < 0
}

// SetReadProfile 更换主机信任或认证身份时中断使用旧身份的读取。
func (c *Catalog) SetReadProfile(ctx context.Context, host string, p domain.ReadProfile) error {
	if !resourceID.MatchString(host) || !validLoginName(p.Username) {
		return errors.New("invalid SSH login identity")
	}
	if !validFingerprint(p.HostKey) {
		return errors.New("invalid host key fingerprint")
	}
	if p.CredentialID != "" {
		if !resourceID.MatchString(p.CredentialID) || p.Identity != "" {
			return errors.New("expected one credential source")
		}
	} else if !validFingerprint(p.Identity) {
		return errors.New("invalid identity fingerprint")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.store.SetReadProfile(ctx, host, p); err != nil {
		return err
	}
	c.invalidateProbe(host, "")
	for r := range c.active {
		if r.host == host || slices.ContainsFunc(r.prefix, func(n domain.RouteNodeFacts) bool { return n.ID == host }) {
			r.cancel(port.ErrDenied)
		}
	}
	return nil
}

// ReadFile 在固定工作空间和已验证的主体链下读取有限大小的普通文件。
func (c *Catalog) ReadFile(ctx context.Context, chain []domain.Principal, id, name string) (data []byte, err error) {
	return c.readFile(ctx, chain, id, name, nil)
}

// ReadBrowserFile 从交互登录用户已获授权的工作空间读取文件，允许使用目录固定的读取路线。
func (c *Catalog) ReadBrowserFile(ctx context.Context, user domain.Principal, id, name string) ([]byte, error) {
	if user.Kind != "user" {
		return nil, port.ErrDenied
	}
	return c.readFile(ctx, []domain.Principal{user}, id, name, func(context.Context, string) bool { return true })
}

// ReadAgentFile 在已登录用户直接选中的智能体回合内读取，使用跳板前向发起者确认当前文件。
func (c *Catalog) ReadAgentFile(ctx context.Context, agent, id, name string, confirm func(context.Context, string) bool) ([]byte, error) {
	catalog, chain, err := DirectAccess(ctx, agent)
	if err != nil || catalog != c {
		return nil, port.ErrDenied
	}
	return c.readFile(ctx, chain, id, name, func(ctx context.Context, route string) bool {
		if confirm == nil || !confirm(ctx, route) {
			return false
		}
		current, _, err := DirectAccess(ctx, agent)
		return err == nil && current == c
	})
}

func (c *Catalog) readFile(ctx context.Context, chain []domain.Principal, id, name string, confirm func(context.Context, string) bool) (data []byte, err error) {
	if !validChain(chain) || !resourceID.MatchString(id) {
		return nil, port.ErrDenied
	}
	ctx, timeout := context.WithTimeout(ctx, 30*time.Second)
	defer timeout()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var active *fileRead
	defer func() {
		// 撤权、最终状态和结果释放在同一临界区判定。
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.active, active)
		if cause := context.Cause(ctx); cause != nil {
			data, err = nil, cause
		}
		auditCtx, done := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer done()
		record := domain.AuditEntry{Action: event.ActionRemoteReadFile, Resource: id, Actors: chain, Outcome: readOutcome(err)}
		if auditErr := c.store.RecordAudit(auditCtx, record); auditErr != nil {
			data, err = nil, errors.Join(err, fmt.Errorf("persist remote read audit: %w", auditErr))
		}
	}()
	if !validFileName(name) {
		return nil, ErrInvalidPath
	}
	if c.reader == nil {
		return nil, errors.New("remote file reader unavailable")
	}
	c.mu.Lock()
	target, err := c.store.ReadTarget(ctx, id, chain)
	if err != nil {
		c.mu.Unlock()
		return nil, err
	}
	if len(target.Prefix) > 0 && confirm == nil {
		c.mu.Unlock()
		return nil, port.ErrDenied
	}
	if len(c.active) >= 32 {
		c.mu.Unlock()
		return nil, ErrReadCapacity
	}
	active = &fileRead{route: target.RouteID, prefix: target.Prefix, credential: target.Profile.CredentialID, workspace: id, host: target.Workspace.HostID, chain: slices.Clone(chain), cancel: cancel}
	c.active[active] = struct{}{}
	c.mu.Unlock()
	if len(target.Prefix) > 0 && !confirm(ctx, target.RouteID) {
		return nil, port.ErrDenied
	}
	if cause := context.Cause(ctx); cause != nil {
		return nil, cause
	}
	data, err = c.reader.ReadFile(ctx, target, name)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func validFileName(name string) bool {
	return fs.ValidPath(name) && name != "." && len(name) <= 4096 && !strings.ContainsAny(name, "\\:") && strings.IndexFunc(name, unicode.IsControl) < 0
}

func readOutcome(err error) string {
	switch {
	case err == nil:
		return "ok"
	case errors.Is(err, port.ErrDenied):
		return "denied"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	default:
		return "failed"
	}
}
