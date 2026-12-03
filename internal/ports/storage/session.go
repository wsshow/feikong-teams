package storage

import (
	"context"
	"io"

	domainsession "fkteams/internal/domain/session"
)

// SessionRepository 管理会话元数据和资源生命周期。
type SessionRepository interface {
	ListSessions(ctx context.Context) ([]domainsession.Record, error)
	CreateSession(ctx context.Context, metadata domainsession.Metadata) (domainsession.Metadata, bool, error)
	LoadSession(ctx context.Context, sessionID string) (domainsession.Metadata, error)
	UpdateSession(ctx context.Context, sessionID string, update func(*domainsession.Metadata) error) (domainsession.Metadata, error)
	DeleteSession(ctx context.Context, sessionID string) error
	// ClearSessionHistory 清除会话历史及队列，保留元数据；活跃会话返回冲突。
	ClearSessionHistory(ctx context.Context, sessionID string) error
}

// ToolResultArchive 打开会话持有的只读工具结果归档。
type ToolResultArchive interface {
	OpenToolResult(context.Context, string, string) (io.ReadCloser, int64, error)
}
