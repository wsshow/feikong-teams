package remote

import (
	"context"
	"crypto/rand"
	"errors"
	port "fkteams/internal/ports/remote"
	"net"
	"slices"
	"strings"

	domain "fkteams/internal/domain/remote"
)

// ErrRouteInput 表示候选路线包含无效的节点或跳数。
var ErrRouteInput = errors.New("invalid route review input")

// ReviewRoute 检查候选路线的跳数、环路和信任材料；最后一个节点为目标。
func (c *Catalog) ReviewRoute(ctx context.Context, ids []string, maxJumps int) (domain.RouteReview, error) {
	if len(ids) < 1 || len(ids) > 33 || maxJumps < 0 || maxJumps > 32 {
		return domain.RouteReview{}, ErrRouteInput
	}
	for _, id := range ids {
		if !resourceID.MatchString(id) {
			return domain.RouteReview{}, ErrRouteInput
		}
	}
	nodes, err := c.store.RouteNodeFacts(ctx, ids)
	if err != nil {
		return domain.RouteReview{}, err
	}
	if len(nodes) != len(ids) {
		return domain.RouteReview{}, errors.New("incomplete route snapshot")
	}
	review := domain.RouteReview{OverLimit: len(ids)-1 > maxJumps, Steps: make([]domain.RouteReviewStep, 0, len(ids))}
	review.Valid = !review.OverLimit
	seenIDs := map[string]bool{}
	seenAddresses := map[string]bool{}
	for _, n := range nodes {
		step := domain.RouteReviewStep{ID: n.ID, Issues: []string{}}
		address := canonicalEndpoint(n.Address)
		if seenIDs[n.ID] || (address != "" && seenAddresses[address]) {
			step.Issues = append(step.Issues, "repeated_node")
		}
		seenIDs[n.ID] = true
		if address == "" {
			step.Issues = append(step.Issues, "unknown_host")
		} else {
			seenAddresses[address] = true
			if !validFingerprint(n.HostKey) {
				step.Issues = append(step.Issues, "missing_host_trust")
			}
			if n.Revoked {
				step.Issues = append(step.Issues, "revoked_credential")
			} else if n.VaultRevision == "" && !validFingerprint(n.Identity) {
				step.Issues = append(step.Issues, "missing_identity")
			}
		}
		if len(step.Issues) > 0 {
			review.Valid = false
		}
		review.Steps = append(review.Steps, step)
	}
	return review, nil
}

func canonicalEndpoint(address string) string {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return ""
	}
	if ip := net.ParseIP(host); ip != nil {
		host = ip.String()
	} else {
		host = strings.ToLower(strings.TrimSuffix(host, "."))
	}
	return net.JoinHostPort(host, port)
}

// SaveRoute 核对节点和端点唯一性，并原子替换保存的跳板及目标。
func (c *Catalog) SaveRoute(ctx context.Context, r domain.Route) error {
	if !resourceID.MatchString(r.ID) || r.MaxJumps < 0 || r.MaxJumps > 32 || len(r.Prefix) > r.MaxJumps || len(r.Targets) == 0 {
		return ErrRouteInput
	}
	ids := append(slices.Clone(r.Prefix), r.Targets...)
	for _, id := range ids {
		if !resourceID.MatchString(id) {
			return ErrRouteInput
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	facts, err := c.store.RouteNodeFacts(ctx, ids)
	if err != nil {
		return err
	}
	if len(facts) != len(ids) {
		return ErrRouteInput
	}
	seen := map[string]bool{}
	for _, n := range facts {
		addr := canonicalEndpoint(n.Address)
		if addr == "" || seen[addr] {
			return ErrRouteInput
		}
		seen[addr] = true
	}
	expected := r.Revision
	r.Revision = rand.Text()
	if err := c.store.SaveRoute(ctx, r, expected); err != nil {
		return err
	}
	c.cancelRoute(r.ID, r.Targets)
	return nil
}

// DeleteRoute 删除指定版本的保存路线并中止使用该版本的验证。
func (c *Catalog) DeleteRoute(ctx context.Context, id, rev string) error {
	if !resourceID.MatchString(id) || rev == "" {
		return ErrRouteInput
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.store.DeleteRoute(ctx, id, rev); err != nil {
		return err
	}
	c.cancelRoute(id, nil)
	return nil
}
func (c *Catalog) cancelRoute(id string, targets []string) {
	for key, lease := range c.browsers {
		if slices.Contains(targets, key.host) || usesRoute(lease.nodes, id, targets) {
			c.dropBrowser(key, port.ErrDenied)
		}
	}
	for read := range c.active {
		if read.route == id || slices.Contains(targets, read.host) {
			read.cancel(port.ErrDenied)
		}
	}
	for active := range c.probes {
		if active.route == id || usesRoute(active.nodes, id, targets) {
			active.cancel(port.ErrDenied)
		}
	}
}

func usesRoute(nodes []domain.RouteNodeFacts, id string, targets []string) bool {
	return slices.ContainsFunc(nodes, func(n domain.RouteNodeFacts) bool { return n.FileRoute == id || slices.Contains(targets, n.ID) })
}
