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
	browser                            *browserLease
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
	return c.readFile(ctx, chain, id, name, false, nil)
}

// ReadBrowserFile 从交互登录用户已获授权的工作空间读取文件，允许使用目录固定的读取路线。
func (c *Catalog) ReadBrowserFile(ctx context.Context, user domain.Principal, id, name string) ([]byte, error) {
	if user.Kind != "user" {
		return nil, port.ErrDenied
	}
	return c.readFile(ctx, []domain.Principal{user}, id, name, true, func(context.Context, string) bool { return true })
}

func (c *Catalog) readFile(ctx context.Context, chain []domain.Principal, id, name string, browser bool, confirm func(context.Context, string) bool) (data []byte, err error) {
	return withWorkspaceAccess(c, ctx, chain, id, event.ActionRemoteReadFile, validFileName(name), browser, confirm, func(ctx context.Context, target domain.ReadTarget, reader port.FileReader) ([]byte, error) {
		return reader.ReadFile(ctx, target, name)
	})
}

// ConnectedHostInfo 在当前浏览器直接连接的服务器上读取主机状态。
func (c *Catalog) ConnectedHostInfo(ctx context.Context, agent, id, detail string) (*domain.HostInfo, error) {

	catalog, chain, err := DirectAccess(ctx, agent)
	if err != nil || c != catalog {
		return nil, port.ErrDenied
	}
	return withTargetAccess(c, ctx, chain, id, event.ActionRemoteHostInfo, true, connectedServer, nil, func(ctx context.Context, t domain.ReadTarget, source port.FileReader) (*domain.HostInfo, error) {
		files, ok := source.(port.BrowserFiles)
		if !ok {
			return nil, ErrConnectFirst
		}
		return files.HostInfo(ctx, t, detail)
	})
}

// ConnectedHostCapabilities 探测服务器直连可用的诊断和文件读取能力。
func (c *Catalog) ConnectedHostCapabilities(ctx context.Context, agent, id string) (*domain.FileCapabilities, error) {

	if TerminalTask(ctx) {
		return nil, port.ErrDenied
	}
	catalog, chain, err := DirectAccess(ctx, agent)
	if err != nil || catalog != c {
		return nil, port.ErrDenied
	}
	return withTargetAccess(c, ctx, chain, id, event.ActionRemoteCapabilities, true, connectedServer, nil, func(ctx context.Context, t domain.ReadTarget, source port.FileReader) (*domain.FileCapabilities, error) {
		files, ok := source.(port.BrowserFiles)
		if !ok {
			return nil, ErrConnectFirst
		}
		caps := files.FileCapabilities()
		caps.TerminalMode = "observe"
		caps.SSHExec = "unconfirmed"
		probe, _ := domain.DiagnosticCommand("uptime")
		if result, e := files.RunCommand(ctx, t, probe); e == nil && result != nil {
			caps.SSHExec = "available"
		}
		if ctx.Value(callerKey{}).(callerAccess).editOwner {
			caps.ServiceActions = domain.ServiceActions()
		}
		return &caps, nil
	})
}

type readScope uint8

const (
	registeredWorkspace readScope = iota
	interactiveWorkspace
	connectedServer
)

func withWorkspaceAccess[T any](c *Catalog, ctx context.Context, chain []domain.Principal, id, action string, validPath, browser bool, confirm func(context.Context, string) bool, read func(context.Context, domain.ReadTarget, port.FileReader) (T, error)) (data T, err error) {
	scope := registeredWorkspace
	if browser {
		scope = interactiveWorkspace
	}
	return withTargetAccess(c, ctx, chain, id, action, validPath, scope, confirm, read)
}

func withTargetAccess[T any](c *Catalog, ctx context.Context, chain []domain.Principal, id, action string, validPath bool, scope readScope, confirm func(context.Context, string) bool, read func(context.Context, domain.ReadTarget, port.FileReader) (T, error)) (data T, err error) {
	var zero T
	if !validChain(chain) || !resourceID.MatchString(id) {
		return zero, port.ErrDenied
	}
	if action != event.ActionRemoteTerminalRun {
		var timeout context.CancelFunc
		ctx, timeout = context.WithTimeout(ctx, 30*time.Second)
		defer timeout()
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var active *fileRead
	defer func() {
		// 撤权、最终状态和结果释放在同一临界区判定。
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.active, active)
		if cause := context.Cause(ctx); cause != nil {
			data, err = zero, cause
		}
		if len(chain) == 2 && chain[1].Kind == "agent" {
			if access, ok := ctx.Value(callerKey{}).(callerAccess); ok && (access.valid == nil || !access.valid()) {
				data, err = zero, port.ErrDenied
			}
		}
		auditCtx, done := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer done()
		outcome := readOutcome(err)
		if result, ok := any(data).(*domain.CommandResult); ok && result != nil && err == nil {
			outcome = fmt.Sprintf("exit_%d", result.ExitCode)
		}
		resource := id
		if scope == connectedServer {
			resource = "host:" + id
		}
		record := domain.AuditEntry{Action: action, Resource: resource, Actors: chain, Outcome: outcome}
		if auditErr := c.store.RecordAudit(auditCtx, record); auditErr != nil {
			data, err = zero, errors.Join(err, fmt.Errorf("persist remote read audit: %w", auditErr))
		}
	}()
	if !validPath {
		return zero, ErrInvalidPath
	}
	if c.reader == nil {
		return zero, errors.New("remote file reader unavailable")
	}
	c.mu.Lock()
	var target domain.ReadTarget
	var lease *browserLease
	if scope == connectedServer {
		target, lease, err = c.connectedHostTarget(ctx, id, chain, true)
	} else {
		target, lease, err = c.fileTarget(ctx, id, chain, scope == interactiveWorkspace)
	}
	isWrite := action == event.ActionRemoteSyncApply || action == event.ActionRemoteUploadPrepare || action == event.ActionRemoteUploadPart || action == event.ActionRemoteUploadPublish || action == event.ActionRemoteUploadCleanup
	if err == nil && isWrite && lease == nil {
		err = ErrConnectFirst
	}
	if err != nil {
		c.mu.Unlock()
		return zero, err
	}
	if len(target.Prefix) > 0 && confirm == nil {
		c.mu.Unlock()
		return zero, port.ErrDenied
	}
	if len(c.active) >= 32 {
		c.mu.Unlock()
		return zero, ErrReadCapacity
	}
	source := c.reader
	if lease != nil {
		source = lease.files
	}
	active = &fileRead{edit: isWrite, browser: lease, route: target.RouteID, prefix: target.Prefix, credential: target.Profile.CredentialID, workspace: id, host: target.Workspace.HostID, chain: slices.Clone(chain), cancel: cancel}
	c.active[active] = struct{}{}
	c.mu.Unlock()
	if len(target.Prefix) > 0 && !confirm(ctx, target.RouteID) {
		return zero, port.ErrDenied
	}
	if cause := context.Cause(ctx); cause != nil {
		return zero, cause
	}
	data, err = read(ctx, target, source)
	if err != nil {
		return zero, err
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

// AgentOutputPage 在回合绑定的工作空间租约上读取原始快照的下一页。
func (c *Catalog) AgentOutputPage(ctx context.Context, agent string, cursor domain.OutputCursor) (*domain.OutputPage, error) {
	catalog, chain, err := DirectAccess(ctx, agent)
	if err != nil || catalog != c {
		return nil, port.ErrDenied
	}
	id := cursor.WorkspaceID
	if id != "" || cursor.HostID == "" {
		return nil, port.ErrDenied
	}
	id = cursor.HostID
	return withTargetAccess(c, ctx, chain, id, event.ActionRemoteOutputRead, true, connectedServer, nil, func(_ context.Context, t domain.ReadTarget, source port.FileReader) (*domain.OutputPage, error) {
		files, ok := source.(port.BrowserFiles)
		if !ok {
			return nil, ErrConnectFirst
		}
		return files.ReadOutput(t.Workspace, cursor)
	})
}

// 这些操作只能使用本回合绑定的浏览器连接，不能回退到后台读取身份。
