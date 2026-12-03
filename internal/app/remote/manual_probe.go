package remote

import (
	"context"
	"errors"
	"fkteams/internal/domain/event"
	domain "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
	"slices"
	"time"
)

// ManualProbe 仅装配在通过所有者认证的 HTTP 入口。
type ManualProbe struct {
	catalog   *Catalog
	transport port.HandshakeProbe
	vault     port.ProbeVault
}

// NewManualProbe 创建请求级路线验证用例。
func NewManualProbe(c *Catalog, t port.HandshakeProbe, v port.ProbeVault) *ManualProbe {
	if pool, ok := t.(port.SharedHandshakeProbe); ok {
		c.mu.Lock()
		c.invalidatePrefixes = pool.Invalidate
		c.mu.Unlock()
	}
	return &ManualProbe{catalog: c, transport: t, vault: v}
}

type activeProbe struct {
	route  string
	scope  string
	nodes  []domain.RouteNodeFacts
	cancel context.CancelCauseFunc
}

func (c *Catalog) invalidateProbe(host, credential string) {
	if c.invalidatePrefixes != nil {
		c.invalidatePrefixes(host, credential)
	}
	for probe := range c.probes {
		for _, n := range probe.nodes {
			if n.ID == host || (credential != "" && n.CredentialID == credential) {
				probe.cancel(port.ErrDenied)
				break
			}
		}
	}
}

// Verify 验证单一共享前缀和一至两个目标，快照变更时中止本次检查。
func (p *ManualProbe) Verify(ctx context.Context, prefix, targets []string, limit int, key []byte) (result domain.ProbeResult, err error) {
	return p.VerifySession(ctx, "", prefix, targets, limit, key)
}

// VerifySession 对每个请求重新读取目录、核验凭证，再使用该管理会话的租约。
func (p *ManualProbe) VerifySession(ctx context.Context, scope string, prefix, targets []string, limit int, key []byte) (result domain.ProbeResult, err error) {
	return p.verify(ctx, probeRequest{scope: scope, prefix: prefix, targets: targets, limit: limit, vaultKey: key})
}

// VerifyRoute 在目录锁内核对保存的版本、跳点及目标绑定。
func (p *ManualProbe) VerifyRoute(ctx context.Context, scope, id, rev string, targets []string, key []byte) (domain.ProbeResult, error) {
	if !resourceID.MatchString(id) || rev == "" {
		return domain.ProbeResult{}, ErrRouteInput
	}
	return p.verify(ctx, probeRequest{scope: scope, route: id, revision: rev, targets: targets, vaultKey: key})
}

type passwordLogin struct {
	username, hostKey string
	password          []byte
}

// VerifyPassword 对已登记的单台主机执行一次 SSH 密码认证，认证材料仅用于当前请求。
func (p *ManualProbe) VerifyPassword(ctx context.Context, host, username, hostKey string, password []byte) (domain.ProbeResult, error) {
	if !validLoginName(username) || len(password) == 0 || len(password) > 4096 || (hostKey != "" && !validFingerprint(hostKey)) {
		return domain.ProbeResult{}, ErrRouteInput
	}
	return p.verify(ctx, probeRequest{targets: []string{host}, direct: &passwordLogin{username: username, hostKey: hostKey, password: password}})
}

type probeRequest struct {
	scope, route, revision string
	prefix, targets        []string
	limit                  int
	vaultKey               []byte
	direct                 *passwordLogin
}

func (p *ManualProbe) verify(ctx context.Context, req probeRequest) (result domain.ProbeResult, err error) {
	prefix, targets := req.prefix, req.targets
	if len(targets) < 1 || len(targets) > 2 || req.limit < 0 || req.limit > 32 || len(prefix) > req.limit {
		return result, ErrRouteInput
	}
	ctx, timeout := context.WithTimeout(ctx, 45*time.Second)
	defer timeout()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	c := p.catalog
	c.mu.Lock()
	if len(c.probes) >= 8 || (req.scope == "" && len(c.probes) > 0) {
		c.mu.Unlock()
		return result, ErrReadCapacity
	}
	if req.route != "" {
		r, err := c.store.Route(ctx, req.route)
		if err != nil || r.Revision != req.revision {
			c.mu.Unlock()
			return result, port.ErrDenied
		}
		for _, id := range targets {
			if !slices.Contains(r.Targets, id) {
				c.mu.Unlock()
				return result, port.ErrDenied
			}
		}
		prefix = r.Prefix
	}
	ids := append(slices.Clone(prefix), targets...)
	seen := map[string]bool{}
	for _, id := range ids {
		if !resourceID.MatchString(id) || seen[id] {
			c.mu.Unlock()
			return result, ErrRouteInput
		}
		seen[id] = true
	}
	nodes, err := c.store.RouteNodeFacts(ctx, ids)
	if err == nil {
		err = req.prepareNodes(ids, nodes)
	}
	if err != nil {
		c.mu.Unlock()
		return result, err
	}
	logins := map[string]port.ProbeLogin{}
	defer func() {
		for _, login := range logins {
			clear(login.Secret)
			clear(login.Passphrase)
		}
	}()
	for _, n := range nodes {
		if req.direct != nil {
			logins[n.ID] = port.ProbeLogin{Kind: "password", Secret: req.direct.password}
		} else if n.VaultRevision != "" {
			login, err := p.unlockLogin(ctx, n, req.vaultKey)
			if err != nil {
				c.mu.Unlock()
				return result, err
			}
			logins[n.ID] = login
		}
	}
	active := &activeProbe{route: req.route, scope: req.scope, nodes: nodes, cancel: cancel}
	c.probes[active] = struct{}{}
	c.mu.Unlock()
	defer func() { c.mu.Lock(); delete(c.probes, active); c.mu.Unlock() }()
	if pool, ok := p.transport.(port.SharedHandshakeProbe); ok && req.scope != "" {
		result = pool.CheckSession(ctx, req.scope, nodes, len(prefix), logins)
	} else {
		result = p.transport.Check(ctx, nodes, len(prefix), logins)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	err = context.Cause(ctx)
	auditCtx, done := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer done()
	for i, id := range targets {
		outcome := readOutcome(err)
		if err == nil && (i >= len(result.Targets) || result.Targets[i].Status != "verified") {
			outcome = "failed"
		}
		err = errors.Join(err, c.store.RecordAudit(auditCtx, domain.AuditEntry{Action: event.ActionRemoteProbeRoute, Resource: id, Actors: []domain.Principal{port.AdminAuditActor(ctx)}, Outcome: outcome}))
	}
	if err != nil {
		return domain.ProbeResult{}, err
	}
	return result, nil
}
func (req probeRequest) prepareNodes(ids []string, nodes []domain.RouteNodeFacts) error {
	if req.direct == nil {
		return checkProbeNodes(ids, nodes)
	}
	if len(nodes) != 1 || nodes[0].ID != ids[0] || nodes[0].Address == "" || nodes[0].Revoked {
		return ErrRouteInput
	}
	node := &nodes[0]
	if node.HostKey != "" && req.direct.hostKey != "" && node.HostKey != req.direct.hostKey {
		return port.ErrDenied
	}
	node.Username = req.direct.username
	if node.HostKey == "" {
		node.HostKey = req.direct.hostKey
	}
	return nil
}

func checkProbeNodes(ids []string, nodes []domain.RouteNodeFacts) error {
	if len(ids) != len(nodes) {
		return ErrRouteInput
	}
	seen := map[string]bool{}
	for i, n := range nodes {
		address := canonicalEndpoint(n.Address)
		if n.ID != ids[i] || address == "" || seen[address] || n.Username == "" || n.Revoked || !validFingerprint(n.HostKey) || (n.VaultRevision == "" && !validFingerprint(n.Identity)) {
			return ErrRouteInput
		}
		seen[address] = true
	}
	return nil
}

// ReleaseSession 中止此管理会话的验证，立即释放其闲置前缀。
func (p *ManualProbe) ReleaseSession(scope string) {
	if scope == "" {
		return
	}
	c := p.catalog
	c.mu.Lock()
	defer c.mu.Unlock()
	for active := range c.probes {
		if active.scope == scope {
			active.cancel(port.ErrDenied)
		}
	}
	if pool, ok := p.transport.(port.SharedHandshakeProbe); ok {
		pool.ReleaseSession(scope)
	}
}

// Close 等待实例私有的跳板传输退出。
func (p *ManualProbe) Close() {
	if pool, ok := p.transport.(port.SharedHandshakeProbe); ok {
		pool.Close()
	}
}
