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
	route   string
	scope   string
	browser string
	nodes   []domain.RouteNodeFacts
	cancel  context.CancelCauseFunc
}

func (c *Catalog) invalidateProbe(host, credential string) {
	for key, lease := range c.browsers {
		if slices.ContainsFunc(lease.nodes, func(n domain.RouteNodeFacts) bool {
			return n.ID == host || credential != "" && n.CredentialID == credential
		}) {
			c.dropBrowser(key, port.ErrDenied)
		}
	}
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
func (p *ManualProbe) VerifyPassword(ctx context.Context, host, username, hostKey string, password, vaultKey []byte) (domain.ProbeResult, error) {
	if !validLoginName(username) || len(password) == 0 || len(password) > 4096 || hostKey != "" && !validFingerprint(hostKey) {
		return domain.ProbeResult{}, ErrRouteInput
	}
	return p.verify(ctx, probeRequest{targets: []string{host}, vaultKey: vaultKey, direct: &passwordLogin{username, hostKey, password}})
}

// JumpLogin 用于本次连接中尚无保存身份的跳板，凭据绑定主机和地址。
type JumpLogin struct {
	Address  string `json:"address"`
	Username string `json:"username"`
	HostKey  string `json:"host_key"`
	Password []byte `json:"password"`
}

// BrowserLogin 包含当前目标的交互登录选择。解锁材料仅在本次拨号中使用。
type BrowserLogin struct {
	Username, HostKey, Mode string
	Password, VaultKey      []byte
	Remember                bool
	Jumps                   map[string]JumpLogin
}

// ConnectBrowser 按目标保存的路线建立交互连接，并在最终认证完成后按需记住登录。
func (p *ManualProbe) ConnectBrowser(ctx context.Context, scope, host string, input BrowserLogin) (domain.ProbeResult, error) {
	if scope == "" {
		return domain.ProbeResult{}, port.ErrDenied
	}
	req := probeRequest{browser: scope, targets: []string{host}, vaultKey: input.VaultKey, jumps: input.Jumps}
	switch input.Mode {
	case "":
		if !validLoginName(input.Username) || len(input.Password) == 0 || len(input.Password) > 4096 || input.HostKey != "" && !validFingerprint(input.HostKey) {
			return domain.ProbeResult{}, ErrRouteInput
		}
		req.direct = &passwordLogin{input.Username, input.HostKey, input.Password}
		req.remember = input.Remember
	case "agent", "saved", "vault":
		if input.Username != "" || input.HostKey != "" || len(input.Password) > 0 || input.Remember {
			return domain.ProbeResult{}, ErrRouteInput
		}
		req.mode = input.Mode
	default:
		return domain.ProbeResult{}, ErrRouteInput
	}
	return p.verify(ctx, req)
}

// ForgetBrowserLogin 删除保存的密码并中止对此主机的在途登录。
func (p *ManualProbe) ForgetBrowserLogin(ctx context.Context, host string) error {
	c := p.catalog
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := p.vault.ForgetBrowserPassword(ctx, host); err != nil {
		return err
	}
	c.invalidateProbe(host, "")
	return nil
}

type probeRequest struct {
	jumps                  map[string]JumpLogin
	mode                   string
	remember               bool
	browser                string
	scope, route, revision string
	prefix, targets        []string
	limit                  int
	vaultKey               []byte
	direct                 *passwordLogin
}

// 调用方持有目录锁。为尚在认证的浏览器连接预留名额，同一目标避免重复拨号。
func (c *Catalog) canStartProbe(req probeRequest) bool {
	if len(c.probes) >= 8 {
		return false
	}
	if req.browser == "" {
		return req.scope != "" || len(c.probes) == 0
	}
	key := browserKey{req.browser, req.targets[0]}
	count := len(c.browsers)
	for probe := range c.probes {
		if probe.browser == "" {
			continue
		}
		other := browserKey{probe.browser, probe.nodes[len(probe.nodes)-1].ID}
		if other == key {
			return false
		}
		if c.browsers[other] == nil {
			count++
		}
	}
	return c.browsers[key] != nil || count < 32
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
	if !c.canStartProbe(req) {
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
	logins := map[string]port.ProbeLogin{}
	defer func() {
		for _, login := range logins {
			clear(login.Secret)
			clear(login.Passphrase)
		}
	}()
	nodes, err := p.prepareLogins(ctx, req, ids, logins)
	prefixCount := len(nodes) - len(targets)
	if err != nil {
		c.mu.Unlock()
		return result, err
	}
	active := &activeProbe{browser: req.browser, route: req.route, scope: req.scope, nodes: nodes, cancel: cancel}
	c.probes[active] = struct{}{}
	c.mu.Unlock()
	defer func() { c.mu.Lock(); delete(c.probes, active); c.mu.Unlock() }()
	var files port.BrowserFiles
	if req.browser != "" {
		connector, ok := p.transport.(port.BrowserConnector)
		if !ok {
			return result, errors.New("interactive SFTP unavailable")
		}
		files, result = connector.ConnectFiles(ctx, nodes, logins)
	} else if pool, ok := p.transport.(port.SharedHandshakeProbe); ok && req.scope != "" {
		result = pool.CheckSession(ctx, req.scope, nodes, prefixCount, logins)
	} else {
		result = p.transport.Check(ctx, nodes, prefixCount, logins)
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
		if files != nil {
			files.Close()
		}
		return domain.ProbeResult{}, err
	}
	if files != nil {
		host := domain.Host{ID: targets[0], Address: nodes[len(nodes)-1].Address}
		pin := result.Targets[0].VerifiedHostKey
		if !validFingerprint(pin) {
			files.Close()
			return domain.ProbeResult{}, ErrRouteInput
		}
		if err = p.vault.TrustBrowserHost(ctx, host, pin); err == nil && req.remember {
			err = p.vault.SaveBrowserPassword(ctx, host, req.direct.username, pin, req.direct.password)
		}
		if err != nil {
			files.Close()
			return domain.ProbeResult{}, err
		}
		key := browserKey{req.browser, host.ID}
		c.installBrowser(key, nodes, files)
	}

	return result, nil
}

// 调用者持有目录锁。根据当前绑定解析完整路线，并按节点装配凭据。
func (p *ManualProbe) prepareLogins(ctx context.Context, req probeRequest, ids []string, logins map[string]port.ProbeLogin) ([]domain.RouteNodeFacts, error) {
	c := p.catalog
	nodes, err := c.store.RouteNodeFacts(ctx, ids)
	if err != nil {
		return nil, err
	}
	if req.browser != "" || req.direct != nil {
		if len(nodes) != 1 || nodes[0].Address == "" {
			return nil, ErrRouteInput
		}
		if nodes[0].FileRoute != "" {
			inv, err := c.store.OwnerInventory(ctx)
			if err != nil {
				return nil, err
			}
			ids, err = connectionPath(nodes[0].ID, inv)
			if err != nil {
				return nil, err
			}
			nodes, err = c.store.RouteNodeFacts(ctx, ids)
			if err != nil {
				return nil, err
			}
		}
		return nodes, p.browserLogins(ctx, req, ids, nodes, logins)
	}
	if err := checkProbeNodes(ids, nodes); err != nil {
		return nil, err
	}
	for _, n := range nodes {
		if n.VaultRevision != "" {
			logins[n.ID], err = p.unlockLogin(ctx, n, req.vaultKey)
			if err != nil {
				return nil, err
			}
		}
	}
	return nodes, nil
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

// Close 释放交互文件连接，并等待实例私有的跳板传输退出。
func (p *ManualProbe) Close() {
	p.catalog.mu.Lock()
	for key := range p.catalog.browsers {
		p.catalog.dropBrowser(key, port.ErrDenied)
	}
	p.catalog.mu.Unlock()
	if pool, ok := p.transport.(port.SharedHandshakeProbe); ok {
		pool.Close()
	}
}

// HostFingerprint 返回已登记的指纹，或在不提交登录凭据的情况下获取供核对的指纹。
func (p *ManualProbe) HostFingerprint(ctx context.Context, id, algorithm string) (string, error) {
	if !resourceID.MatchString(id) || !slices.Contains([]string{"", "ed25519", "rsa", "ecdsa"}, algorithm) {
		return "", ErrRouteInput
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	nodes, err := p.catalog.store.RouteNodeFacts(ctx, []string{id})
	if err != nil {
		return "", err
	}
	if len(nodes) != 1 || nodes[0].Address == "" {
		return "", ErrRouteInput
	}
	n := nodes[0]
	if algorithm == "" || algorithm == n.HostAlgorithm {
		if n.HostKey != "" {
			return n.HostKey, nil
		}
		if n.BrowserHostKey != "" {
			return n.BrowserHostKey, nil
		}
	}
	if n.FileRoute != "" {
		return "", ErrBrowserRoute
	}
	probe, ok := p.transport.(port.HostKeyProbe)
	if !ok {
		return "", errors.New("host key discovery unavailable")
	}
	n.HostAlgorithm = algorithm
	return probe.OfferedFingerprint(ctx, n)
}
