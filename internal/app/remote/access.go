package remote

import (
	"context"
	"slices"
	"time"

	domain "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
)

type callerKey struct{}
type callerAccess struct {
	catalog        *Catalog
	user, agent    string
	valid          func() bool
	connections    map[browserKey]*browserLease
	terminal       *Terminal
	terminalTaskID string
	editOwner      bool
	jobs           *Jobs
}

// WithDirectAccess 绑定一次已认证的直接智能体调用，鉴权函数随任务结束释放。
func WithDirectAccess(ctx context.Context, catalog *Catalog, user, agent string, valid func() bool) context.Context {
	a := callerAccess{catalog: catalog, user: user, agent: agent, valid: valid}
	scope, _ := ctx.Value(browserScopeKey{}).(string)
	if scope != "" && catalog != nil {
		catalog.mu.Lock()
		a.connections = make(map[browserKey]*browserLease)
		for key, lease := range catalog.browsers {
			if key.scope == scope && time.Since(lease.touched) < browserIdle {
				a.connections[key] = lease
			}
		}
		catalog.mu.Unlock()
	}
	return context.WithValue(ctx, callerKey{}, a)
}

// WithBrowserEditOwner 标记已通过实例所有者校验的浏览器回合，允许本人确认开通工作空间编辑权限。
func WithBrowserEditOwner(ctx context.Context, jobs *Jobs) context.Context {
	a, ok := ctx.Value(callerKey{}).(callerAccess)
	if !ok || len(a.connections) == 0 {
		return ctx
	}
	a.jobs = jobs
	a.editOwner = true
	return context.WithValue(ctx, callerKey{}, a)
}

// WithoutBrowserConnections 移除发起请求所绑定的连接，供队列中的后续回合使用。
func WithoutBrowserConnections(ctx context.Context) context.Context {
	a, ok := ctx.Value(callerKey{}).(callerAccess)
	if !ok || len(a.connections) == 0 {
		return ctx
	}
	a.connections = nil
	a.jobs = nil
	a.editOwner = false
	return context.WithValue(ctx, callerKey{}, a)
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

// AgentWorkspaces 列出直接授权及本回合可复用的浏览器连接中的工作空间。
func AgentWorkspaces(ctx context.Context, agent string) ([]domain.Workspace, error) {
	c, chain, err := DirectAccess(ctx, agent)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if a, _ := ctx.Value(callerKey{}).(callerAccess); a.terminal != nil {
		return []domain.Workspace{}, nil
	}
	explicit, err := c.Visible(ctx, chain)
	if err != nil {
		return nil, err
	}
	access := ctx.Value(callerKey{}).(callerAccess)
	if len(access.connections) == 0 {
		return explicit, nil
	}
	visible, err := c.Visible(ctx, chain[:1])
	if err != nil {
		return nil, err
	}
	allowed := make(map[string]bool, len(explicit))
	for _, w := range explicit {
		allowed[w.ID] = true
	}
	scope, _ := ctx.Value(browserScopeKey{}).(string)
	if !access.valid() {
		return nil, port.ErrDenied
	}
	return slices.DeleteFunc(visible, func(w domain.Workspace) bool {
		key := browserKey{scope, w.HostID}
		lease := c.browsers[key]
		return !allowed[w.ID] && (lease == nil || lease != access.connections[key] || time.Since(lease.touched) >= browserIdle)
	}), nil
}

// HasAgentConnection 核对当前回合仍可复用指定工作空间的浏览器连接。
func (c *Catalog) HasAgentConnection(ctx context.Context, agent, id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	catalog, chain, err := DirectAccess(ctx, agent)
	if err != nil || catalog != c || ctx.Err() != nil {
		return false
	}
	_, lease, err := c.fileTarget(ctx, id, chain, true)
	return err == nil && lease != nil
}

// TerminalTask 判断当前远程工具调用是否来自绑定终端的协作回合。
func TerminalTask(ctx context.Context) bool {
	a, _ := ctx.Value(callerKey{}).(callerAccess)
	return a.terminal != nil
}
