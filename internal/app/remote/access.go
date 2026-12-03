package remote

import (
	"context"

	domain "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
)

type callerKey struct{}
type callerAccess struct {
	catalog     *Catalog
	user, agent string
	valid       func() bool
}

// WithDirectAccess 绑定一次已认证的直接智能体调用，鉴权函数随任务结束释放。
func WithDirectAccess(ctx context.Context, catalog *Catalog, user, agent string, valid func() bool) context.Context {
	return context.WithValue(ctx, callerKey{}, callerAccess{catalog: catalog, user: user, agent: agent, valid: valid})
}

// DirectAccess 按工具实际所属智能体和此回合的身份解析访问链。
func DirectAccess(ctx context.Context, agent string) (*Catalog, []domain.Principal, error) {
	a, ok := ctx.Value(callerKey{}).(callerAccess)
	if !ok || a.catalog == nil || agent == "" || agent != a.agent || a.valid == nil || !a.valid() {
		return nil, nil, port.ErrDenied
	}
	chain := []domain.Principal{{Kind: "user", ID: a.user}, {Kind: "agent", ID: agent}}
	if !validChain(chain) {
		return nil, nil, port.ErrDenied
	}
	return a.catalog, chain, nil
}
