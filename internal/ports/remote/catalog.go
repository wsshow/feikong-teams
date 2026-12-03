// Package remote 声明远程资源目录的持久化契约。
package remote

import (
	"context"
	"errors"
	"fkteams/internal/domain/remote"
)

// ErrDenied 隐藏未授权和不存在的资源之间的差异。
var ErrDenied = errors.New("remote workspace access denied")

// Catalog 保存主机、工作空间和显式的读取授权。
type Catalog interface {
	ManagedGrants(context.Context, remote.Principal) ([]remote.WorkspaceGrants, error)
	CreateReadKey(context.Context, string, remote.Principal, []byte, int64) error
	DeleteReadKey(context.Context, string) error
	ReadKeyPrincipal(context.Context, []byte, int64) (remote.Principal, error)
	RecordAudit(context.Context, remote.AuditEntry) error
	AuditBefore(context.Context, int64) ([]remote.AuditEntry, error)
	CreateHost(context.Context, remote.Host) error
	SetReadProfile(context.Context, string, remote.ReadProfile) error
	ReadTarget(context.Context, string, []remote.Principal) (remote.ReadTarget, error)
	Hosts(context.Context) ([]remote.Host, error)
	DeleteHost(context.Context, string) error
	CreateWorkspace(context.Context, remote.Workspace) error
	DeleteWorkspace(context.Context, string) error
	SetManager(context.Context, string, bool) error
	SetReadGrant(context.Context, remote.Principal, string, remote.Principal, bool) error
	Workspaces(context.Context, []remote.Principal) ([]remote.Workspace, error)
}

// FileReader 在指定目标的工作空间内读取单个普通文件。
type FileReader interface {
	ReadFile(context.Context, remote.ReadTarget, string) ([]byte, error)
}
