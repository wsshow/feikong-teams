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
	CreateHost(context.Context, remote.Host) error
	Hosts(context.Context) ([]remote.Host, error)
	DeleteHost(context.Context, string) error
	CreateWorkspace(context.Context, remote.Workspace) error
	DeleteWorkspace(context.Context, string) error
	SetReadGrant(context.Context, string, remote.Principal, bool) error
	Workspaces(context.Context, []remote.Principal) ([]remote.Workspace, error)
}
