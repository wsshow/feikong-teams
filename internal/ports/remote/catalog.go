// Package remote 声明远程资源目录的持久化契约。
package remote

import (
	"context"
	"errors"
	"fkteams/internal/domain/remote"
)

// ErrDenied 隐藏未授权和不存在的资源之间的差异。
var ErrDenied = errors.New("remote workspace access denied")

// 工作空间根目录的状态由完成认证后的 SFTP 文件检查确定。
var (
	ErrRootMissing             = errors.New("workspace root does not exist")
	ErrRootParentMissing       = errors.New("workspace parent directory does not exist")
	ErrRootInvalid             = errors.New("workspace root must be a canonical directory without symlinks")
	ErrFileTooLarge            = errors.New("remote file exceeds text read limit")
	ErrDirectoryMissing        = errors.New("remote directory no longer exists")
	ErrDirectoryPermission     = errors.New("remote directory permission denied")
	ErrAtomicCreateUnavailable = errors.New("atomic remote file creation unavailable")
)

// RootCreator 只在用例层批准写入后创建已登记的工作空间根目录。
type RootCreator interface {
	CreateRoot(context.Context, remote.ReadTarget, func(func() error) error) error
}

// Catalog 保存主机、工作空间和显式的读取授权。
type Catalog interface {
	SetEditGrant(context.Context, string, string, bool) error
	CanEdit(context.Context, string, string) (bool, error)
	Route(context.Context, string) (remote.Route, error)
	SaveRoute(context.Context, remote.Route, string) error
	DeleteRoute(context.Context, string, string) error
	AgentCredential(context.Context, string) (remote.AgentCredential, error)
	RouteNodeFacts(context.Context, []string) ([]remote.RouteNodeFacts, error)
	CreateAgentCredential(context.Context, string, string) error
	RotateAgentCredential(context.Context, string, string, int64) error
	RevokeAgentCredential(context.Context, string, int64) error
	OwnerInventory(context.Context) (remote.OwnerInventory, error)
	ManagedGrants(context.Context, remote.Principal) ([]remote.WorkspaceGrants, error)
	CreateReadKey(context.Context, string, remote.Principal, []byte, int64) error
	DeleteReadKey(context.Context, string) error
	ReadKeyPrincipal(context.Context, []byte, int64) (remote.Principal, error)
	RecordAudit(context.Context, remote.AuditEntry) error
	AuditBefore(context.Context, int64) ([]remote.AuditEntry, error)
	SaveHostConnection(context.Context, remote.Host, string, []string, string) error
	HostAuditBefore(context.Context, string, int64) ([]remote.AuditEntry, error)
	CreateHost(context.Context, remote.Host) error
	SetReadProfile(context.Context, string, remote.ReadProfile) error
	BrowserReadTarget(context.Context, string, remote.Principal) (remote.ReadTarget, error)
	ReadTarget(context.Context, string, []remote.Principal) (remote.ReadTarget, error)
	Hosts(context.Context) ([]remote.Host, error)
	DeleteHost(context.Context, string) error
	UpdateHostAddress(context.Context, string, string, string) error
	RemoveConnection(context.Context, remote.Host, []remote.Workspace) error
	CreateWorkspace(context.Context, remote.Workspace, *remote.Principal) error
	DeleteWorkspace(context.Context, string) error
	SetManager(context.Context, string, bool) error
	SetReadGrant(context.Context, remote.Principal, string, remote.Principal, bool) error
	Workspaces(context.Context, []remote.Principal) ([]remote.Workspace, error)
}

// FileReader 在指定目标的工作空间内读取单个普通文件。
type FileReader interface {
	ReadFile(context.Context, remote.ReadTarget, string) ([]byte, error)
}

// DirectoryReader 在已验证的读取目标内列出一层目录。
type DirectoryReader interface {
	ListDirectory(context.Context, remote.ReadTarget, string, string) (*remote.DirectoryPage, error)
}

// SignerInspector 检查单个公开指纹在本机 SSH Agent 中的加载状态。
type SignerInspector interface {
	InspectSigner(context.Context, string) (remote.SignerStatus, error)
}

type auditActorKey struct{}

// WithAdminAuditActor 记录通过所有者认证的 Web 用户，仅影响审计归属。
func WithAdminAuditActor(ctx context.Context, actor remote.Principal) context.Context {
	return context.WithValue(ctx, auditActorKey{}, actor)
}

// AdminAuditActor 返回此管理请求的操作人，命令行入口默认为本机管理员。
func AdminAuditActor(ctx context.Context) remote.Principal {
	if actor, ok := ctx.Value(auditActorKey{}).(remote.Principal); ok {
		return actor
	}
	return remote.LocalAdmin()
}

// HandshakeProbe 仅验证已登记路线的身份认证，连接在请求结束时释放。
type HandshakeProbe interface {
	ValidateLogin(ProbeLogin) bool
	Check(context.Context, []remote.RouteNodeFacts, int, map[string]ProbeLogin) remote.ProbeResult
}

// ProbeLogin 持有单次操作中短暂使用的认证材料。
type ProbeLogin struct {
	Kind               string
	Secret, Passphrase []byte
}

// ProbeVault 保存管理员手动实连使用的密文。
type ProbeVault interface {
	TrustBrowserHost(context.Context, remote.Host, string) error
	SaveBrowserPassword(context.Context, remote.Host, string, string, []byte) error
	BrowserPassword(context.Context, remote.Host) (string, string, []byte, error)
	ForgetBrowserPassword(context.Context, string) error
	SaveSealedLogin(context.Context, remote.VaultProfile, []byte, [32]byte, string) error
	SealedLogin(context.Context, string, string) ([]byte, error)
	DeleteSealedLogin(context.Context, string, string) error
}

// SharedHandshakeProbe 管理仅限手动身份验证的跳板租约。
type SharedHandshakeProbe interface {
	HandshakeProbe
	CheckSession(context.Context, string, []remote.RouteNodeFacts, int, map[string]ProbeLogin) remote.ProbeResult
	Invalidate(host, credential string)
	ReleaseSession(scope string)
	Close()
}

// TextWriter 准备有界文本替换，发布前交由用例层重新授权。
type TextWriter interface {
	ReplaceText(context.Context, remote.ReadTarget, string, string, []byte, func(func() error) error) error
}

// BrowserFiles 绑定已认证的临时 SFTP 连接，供当前浏览器操作工作空间文件。
type BrowserFiles interface {
	CommandActivity(remote.Workspace, string) remote.TerminalSnapshot
	Stat(context.Context, remote.ReadTarget, string) (*remote.DirectoryEntry, error)
	ReadOutput(remote.Workspace, remote.OutputCursor) (*remote.OutputPage, error)
	RunCommand(context.Context, remote.ReadTarget, remote.ManagedCommand) (*remote.CommandResult, error)
	ReadBlock(context.Context, remote.ReadTarget, string, int64, int) (*remote.FileBlock, error)
	FileCapabilities() remote.FileCapabilities
	HostInfo(context.Context, remote.ReadTarget, string) (*remote.HostInfo, error)
	CreateDirectory(context.Context, remote.ReadTarget, string, func(func() error) error) error
	ReplaceFile(context.Context, remote.ReadTarget, string, string, []byte, func(func() error) error) error
	UploadTarget(remote.ReadTarget, string) remote.UploadTarget
	RemoveUploadPart(context.Context, remote.ReadTarget, string, string, int) error
	CreateFile(context.Context, remote.ReadTarget, string, []byte, func(func() error) error) error
	FileReader
	DirectoryReader
	TextWriter
	Close()
	Done() <-chan struct{}
}

// HostKeyProbe 只读取注册服务器在 SSH 握手中出示的公钥指纹。
type HostKeyProbe interface {
	OfferedFingerprint(context.Context, remote.RouteNodeFacts) (string, error)
}

// BrowserConnector 通过已核对的 SSH 目标和本次密码打开交互文件连接。
type BrowserConnector interface {
	ConnectFiles(context.Context, []remote.RouteNodeFacts, map[string]ProbeLogin) (BrowserFiles, remote.ProbeResult)
}
