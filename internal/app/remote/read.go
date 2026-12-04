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

// ReadAgentFile 在已登录用户直接选中的智能体回合内读取，使用跳板前向发起者确认当前文件。
func (c *Catalog) ReadAgentFile(ctx context.Context, agent, id, name string, confirm func(context.Context, string) bool) ([]byte, error) {
	catalog, chain, err := DirectAccess(ctx, agent)
	if err != nil || catalog != c {
		return nil, port.ErrDenied
	}
	return c.readFile(ctx, chain, id, name, true, func(ctx context.Context, route string) bool {
		if confirm == nil || !confirm(ctx, route) {
			return false
		}
		current, _, err := DirectAccess(ctx, agent)
		return err == nil && current == c
	})
}

// FileReadResult 是批量读取中单个路径的数据或错误。
type FileReadResult struct {
	Path string
	Data []byte
	Err  error
}

// ReadAgentFiles 将整批结果的释放绑定到同一次授权、取消和审计检查。
func (c *Catalog) ReadAgentFiles(ctx context.Context, agent, id string, paths []string, confirm func(context.Context, string) bool) ([]FileReadResult, error) {
	catalog, chain, err := DirectAccess(ctx, agent)
	if err != nil || catalog != c {
		return nil, port.ErrDenied
	}
	if len(paths) == 0 || len(paths) > 8 {
		return nil, ErrInvalidPath
	}
	return withWorkspaceAccess(c, ctx, chain, id, event.ActionRemoteReadMany, true, true, confirm, func(ctx context.Context, t domain.ReadTarget, source port.FileReader) ([]FileReadResult, error) {
		items := make([]FileReadResult, len(paths))
		for i, name := range paths {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			items[i].Path = name
			if !validFileName(name) {
				items[i].Err = ErrInvalidPath
				continue
			}
			items[i].Data, items[i].Err = source.ReadFile(ctx, t, name)
		}
		return items, nil
	})
}

func (c *Catalog) readFile(ctx context.Context, chain []domain.Principal, id, name string, browser bool, confirm func(context.Context, string) bool) (data []byte, err error) {
	return withWorkspaceAccess(c, ctx, chain, id, event.ActionRemoteReadFile, validFileName(name), browser, confirm, func(ctx context.Context, target domain.ReadTarget, reader port.FileReader) ([]byte, error) {
		return reader.ReadFile(ctx, target, name)
	})
}

// AgentStat 在本次连接中查询工作空间根或精确相对路径的属性。
func (c *Catalog) AgentStat(ctx context.Context, agent, id, name string) (*domain.DirectoryEntry, error) {
	catalog, chain, err := DirectAccess(ctx, agent)
	if err != nil || catalog != c {
		return nil, port.ErrDenied
	}
	return withWorkspaceAccess(c, ctx, chain, id, event.ActionRemoteStat, name == "" || validFileName(name), true, nil, func(ctx context.Context, t domain.ReadTarget, reader port.FileReader) (*domain.DirectoryEntry, error) {
		files, ok := reader.(port.BrowserFiles)
		if !ok {
			return nil, ErrConnectFirst
		}
		return files.Stat(ctx, t, name)
	})
}

// AgentHostInfo 查询本回合已连接工作空间的主机状态。
func (c *Catalog) AgentHostInfo(ctx context.Context, agent, id, detail string) (*domain.HostInfo, error) {
	return c.agentInfo(ctx, agent, id, detail, false)
}

// ConnectedHostInfo 在当前浏览器直接连接的服务器上读取主机状态。
func (c *Catalog) ConnectedHostInfo(ctx context.Context, agent, id, detail string) (*domain.HostInfo, error) {
	return c.agentInfo(ctx, agent, id, detail, true)
}
func (c *Catalog) agentInfo(ctx context.Context, agent, id, detail string, byHost bool) (*domain.HostInfo, error) {
	catalog, chain, err := DirectAccess(ctx, agent)
	if err != nil || c != catalog {
		return nil, port.ErrDenied
	}
	return withTargetAccess(c, ctx, chain, id, event.ActionRemoteHostInfo, true, interactiveScope(byHost), nil, func(ctx context.Context, t domain.ReadTarget, source port.FileReader) (*domain.HostInfo, error) {
		files, ok := source.(port.BrowserFiles)
		if !ok {
			return nil, ErrConnectFirst
		}
		return files.HostInfo(ctx, t, detail)
	})
}

// AgentCapabilities 返回当前已连接工作空间的 SFTP 能力及用户的文本编辑授权。
func (c *Catalog) AgentCapabilities(ctx context.Context, agent, id string) (*domain.FileCapabilities, error) {
	return c.agentCapabilities(ctx, agent, id, false)
}

// ConnectedHostCapabilities 探测服务器直连可用的诊断和文件读取能力。
func (c *Catalog) ConnectedHostCapabilities(ctx context.Context, agent, id string) (*domain.FileCapabilities, error) {
	return c.agentCapabilities(ctx, agent, id, true)
}
func (c *Catalog) agentCapabilities(ctx context.Context, agent, id string, byHost bool) (*domain.FileCapabilities, error) {
	catalog, chain, err := DirectAccess(ctx, agent)
	if err != nil || catalog != c {
		return nil, port.ErrDenied
	}
	return withTargetAccess(c, ctx, chain, id, event.ActionRemoteCapabilities, true, interactiveScope(byHost), nil, func(ctx context.Context, t domain.ReadTarget, source port.FileReader) (*domain.FileCapabilities, error) {
		files, ok := source.(port.BrowserFiles)
		if !ok {
			return nil, ErrConnectFirst
		}
		caps := files.FileCapabilities()
		if !byHost {
			canEdit, err := c.store.CanEdit(ctx, t.Workspace.ID, chain[0].ID)
			if err != nil {
				return nil, err
			}
			caps.TextEditGranted = canEdit
		}
		if TerminalTask(ctx) {
			caps.TerminalMode = "shared_pty"
			caps.DiagnosticCommands = append(caps.DiagnosticCommands, "pwd", "ls", "ls -la", "cd <路径>")
			caps.SSHExec = "available"
			caps.ServiceActions = domain.ServiceActions()
			return &caps, nil
		}
		caps.TerminalMode = "observe"
		caps.SSHExec = "unconfirmed"
		probe, _ := domain.DiagnosticCommand("uptime")
		if result, e := files.RunCommand(ctx, t, probe); e == nil && result != nil {
			caps.SSHExec = "available"
		}
		if ctx.Value(callerKey{}).(callerAccess).editOwner {
			caps.ServiceActions = domain.ServiceActions()
		}
		if !byHost && ctx.Value(callerKey{}).(callerAccess).editOwner {
			caps.BuildProbe = "unconfirmed"
			if ctx.Value(callerKey{}).(callerAccess).jobs != nil {
				cmd, _ := domain.BuildCommand(event.ActionRemoteBuildProfiles, "", "", "")
				if result, e := files.RunCommand(ctx, t, cmd); e == nil && result != nil && result.ExitCode == 0 {
					caps.SSHExec = "available"
					caps.BuildProbe = "available"
					if result.Truncated {
						caps.BuildProbe = "partial"
					}
					for line := range strings.SplitSeq(result.Output, "\n") {
						fields := strings.Fields(line)
						if len(fields) == 0 {
							continue
						}
						profile, ok := strings.CutPrefix(fields[0], "fkteams-build-")
						if ok {
							if name, ok := strings.CutSuffix(profile, "@.service"); ok && domain.ValidBuildProfile(name) {
								caps.BuildProfiles = append(caps.BuildProfiles, name)
							}
						}
					}
				}
			}
		}
		return &caps, nil
	})
}

// ReadAgentBlock 仅在回合已绑定的连接内读取分块；撤权后丢弃本次结果。
func (c *Catalog) ReadAgentBlock(ctx context.Context, agent, id, name string, offset int64, length int) (*domain.FileBlock, error) {
	catalog, chain, err := DirectAccess(ctx, agent)
	if err != nil || catalog != c {
		return nil, port.ErrDenied
	}
	return withWorkspaceAccess(c, ctx, chain, id, event.ActionRemoteDownloadBlock, validFileName(name), true, nil, func(ctx context.Context, t domain.ReadTarget, source port.FileReader) (*domain.FileBlock, error) {
		files, ok := source.(port.BrowserFiles)
		if !ok {
			return nil, ErrConnectFirst
		}
		return files.ReadBlock(ctx, t, name, offset, length)
	})
}

// PublishAgentDownload 在短暂的本地原子发布期间保持原浏览器连接和工作空间授权有效。
func (c *Catalog) PublishAgentDownload(ctx context.Context, agent string, snapshot domain.FileSnapshot, publish func() error) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	catalog, chain, err := DirectAccess(ctx, agent)
	if err != nil || catalog != c || ctx.Err() != nil {
		return port.ErrDenied
	}
	id := snapshot.Workspace.ID
	target, lease, err := c.fileTarget(ctx, id, chain, true)
	if err != nil || lease == nil || target.Address != snapshot.Address || target.Workspace != snapshot.Workspace {
		return port.ErrDenied
	}
	if err := c.store.RecordAudit(ctx, domain.AuditEntry{Action: event.ActionRemoteDownloadPublish, Resource: id, Actors: chain, Outcome: "publishing"}); err != nil {
		return err
	}
	return publish()
}

// ListBrowserDirectory 以当前用户的读取授权列举目录，空路径表示工作空间根目录。
func (c *Catalog) ListBrowserDirectory(ctx context.Context, user domain.Principal, id, name, after string) (*domain.DirectoryPage, error) {
	if user.Kind != "user" {
		return nil, port.ErrDenied
	}
	return c.listDirectory(ctx, []domain.Principal{user}, id, name, after, func(context.Context, string) bool { return true })
}

// ListAgentDirectory 复用回合的工作空间身份列举一级目录。
func (c *Catalog) ListAgentDirectory(ctx context.Context, agent, id, name, after string, confirm func(context.Context, string) bool) (*domain.DirectoryPage, error) {
	catalog, chain, err := DirectAccess(ctx, agent)
	if err != nil || catalog != c {
		return nil, port.ErrDenied
	}
	return c.listDirectory(ctx, chain, id, name, after, confirm)
}

func (c *Catalog) listDirectory(ctx context.Context, chain []domain.Principal, id, name, after string, confirm func(context.Context, string) bool) (*domain.DirectoryPage, error) {
	valid := (name == "" || validFileName(name)) && (after == "" || validFileName(after) && !strings.Contains(after, "/"))
	return withWorkspaceAccess(c, ctx, chain, id, event.ActionRemoteListDirectory, valid, true, confirm, func(ctx context.Context, t domain.ReadTarget, source port.FileReader) (*domain.DirectoryPage, error) {
		reader, ok := source.(port.DirectoryReader)
		if !ok {
			return nil, errors.New("remote directory reader unavailable")
		}
		page, err := reader.ListDirectory(ctx, t, name, after)
		if name == "" && errors.Is(err, port.ErrRootMissing) {
			return nil, &MissingWorkspaceRoot{Workspace: t.Workspace, Address: t.Address}
		}
		return page, err
	})
}

// MissingWorkspaceRoot 是创建前需向用户确认的工作空间与服务器快照。
type MissingWorkspaceRoot struct {
	domain.Workspace
	Address string `json:"address"`
}

func (*MissingWorkspaceRoot) Error() string { return port.ErrRootMissing.Error() }

// CreateBrowserRoot 仅为交互管理请求初始化已确认的根目录，每次创建前重新核对会话和授权。
func (c *Catalog) CreateBrowserRoot(ctx context.Context, user domain.Principal, id string, expected MissingWorkspaceRoot, valid func() bool) error {
	if user.Kind != "user" || port.AdminAuditActor(ctx) != user || valid == nil || !valid() {
		return port.ErrDenied
	}
	_, err := withWorkspaceAccess(c, ctx, []domain.Principal{user}, id, event.ActionRemoteCreateRoot, true, true, func(context.Context, string) bool { return true }, func(ctx context.Context, t domain.ReadTarget, source port.FileReader) (struct{}, error) {
		if t.Workspace != expected.Workspace || t.Address != expected.Address {
			return struct{}{}, ErrRootChanged
		}
		creator, ok := source.(port.RootCreator)
		if !ok {
			return struct{}{}, errors.New("workspace root creation unavailable")
		}
		err := creator.CreateRoot(ctx, t, func(create func() error) error {
			c.mu.Lock()
			defer c.mu.Unlock()
			if cause := context.Cause(ctx); cause != nil {
				return cause
			}
			if !valid() {
				return port.ErrDenied
			}
			if err := c.store.RecordAudit(ctx, domain.AuditEntry{Action: event.ActionRemoteCreateRoot, Resource: id, Actors: []domain.Principal{user}, Outcome: "creating"}); err != nil {
				return err
			}
			return create()
		})
		return struct{}{}, err
	})
	return err
}

// ErrRootChanged 表示弹窗确认的目录或主机地址与当前登记不一致。
var ErrRootChanged = errors.New("confirmed workspace root changed")

type readScope uint8

const (
	registeredWorkspace readScope = iota
	interactiveWorkspace
	connectedServer
)

func interactiveScope(host bool) readScope {
	if host {
		return connectedServer
	}
	return interactiveWorkspace
}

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
		if result, ok := any(data).(*BuildResult); ok && result != nil && result.CommandResult != nil && err == nil {
			outcome = fmt.Sprintf("exit_%d", result.ExitCode)
		}
		if result, ok := any(data).(*TreeSyncResult); ok && result != nil && result.Failed != nil && err == nil {
			outcome = "partial"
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
	if err == nil && (isWrite || needsBrowserLease(action)) && lease == nil {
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

// CanCheckInBackground 查询当前工作空间是否具备独立于网页连接的作业读取身份。
func (c *Catalog) CanCheckInBackground(ctx context.Context, user domain.Principal, id string) (bool, error) {
	if user.Kind != "user" || !validPrincipal(user) || !resourceID.MatchString(id) {
		return false, port.ErrDenied
	}
	_, err := c.store.ReadTarget(ctx, id, []domain.Principal{user})
	if errors.Is(err, port.ErrDenied) {
		return false, nil
	}
	return err == nil, err
}

// AgentOutputPage 在回合绑定的工作空间租约上读取原始快照的下一页。
func (c *Catalog) AgentOutputPage(ctx context.Context, agent string, cursor domain.OutputCursor) (*domain.OutputPage, error) {
	catalog, chain, err := DirectAccess(ctx, agent)
	if err != nil || catalog != c {
		return nil, port.ErrDenied
	}
	id := cursor.WorkspaceID
	if (id == "") == (cursor.HostID == "") {
		return nil, port.ErrDenied
	}
	if cursor.HostID != "" {
		id = cursor.HostID
	}
	return withTargetAccess(c, ctx, chain, id, event.ActionRemoteOutputRead, true, interactiveScope(cursor.HostID != ""), nil, func(_ context.Context, t domain.ReadTarget, source port.FileReader) (*domain.OutputPage, error) {
		files, ok := source.(port.BrowserFiles)
		if !ok {
			return nil, ErrConnectFirst
		}
		return files.ReadOutput(t.Workspace, cursor)
	})
}

// 这些操作只能使用本回合绑定的浏览器连接，不能回退到后台读取身份。
func needsBrowserLease(action string) bool {
	switch action {
	case event.ActionRemoteSyncTree,
		event.ActionRemoteStat,
		event.ActionRemoteOutputRead,
		event.ActionRemoteExec,
		event.ActionRemoteServiceIdentity, event.ActionRemoteServiceControl,
		event.ActionRemoteHostInfo,
		event.ActionRemoteFind,
		event.ActionRemoteCapabilities,
		event.ActionRemoteSync,
		event.ActionRemoteDownloadBlock,
		event.ActionRemoteBuildProfiles,
		event.ActionRemoteBuildList,
		event.ActionRemoteBuildStart,
		event.ActionRemoteBuildGet,
		event.ActionRemoteBuildOutput,
		event.ActionRemoteBuildCancel:
		return true
	default:
		return false
	}
}
