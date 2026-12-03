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
	return &ManualProbe{catalog: c, transport: t, vault: v}
}

type activeProbe struct {
	nodes  []domain.RouteNodeFacts
	cancel context.CancelCauseFunc
}

func (c *Catalog) invalidateProbe(host, credential string) {
	if c.probe == nil {
		return
	}
	for _, n := range c.probe.nodes {
		if n.ID == host || (credential != "" && n.CredentialID == credential) {
			c.probe.cancel(port.ErrDenied)
			return
		}
	}
}

// Verify 验证单一共享前缀和一至两个目标，快照变更时中止本次检查。
func (p *ManualProbe) Verify(ctx context.Context, prefix, targets []string, limit int, key []byte) (result domain.ProbeResult, err error) {
	if len(targets) < 1 || len(targets) > 2 || limit < 0 || limit > 32 || len(prefix) > limit {
		return result, ErrRouteInput
	}
	ids := append(slices.Clone(prefix), targets...)
	seen := map[string]bool{}
	for _, id := range ids {
		if !resourceID.MatchString(id) || seen[id] {
			return result, ErrRouteInput
		}
		seen[id] = true
	}
	ctx, timeout := context.WithTimeout(ctx, 45*time.Second)
	defer timeout()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	c := p.catalog
	c.mu.Lock()
	if c.probe != nil {
		c.mu.Unlock()
		return result, ErrReadCapacity
	}
	nodes, err := c.store.RouteNodeFacts(ctx, ids)
	if err == nil {
		err = checkProbeNodes(ids, nodes)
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
		if n.VaultRevision != "" {
			login, err := p.unlockLogin(ctx, n, key)
			if err != nil {
				c.mu.Unlock()
				return result, err
			}
			logins[n.ID] = login
		}
	}
	c.probe = &activeProbe{nodes: nodes, cancel: cancel}
	c.mu.Unlock()
	defer func() { c.mu.Lock(); c.probe = nil; c.mu.Unlock() }()
	result = p.transport.Check(ctx, nodes, len(prefix), logins)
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
