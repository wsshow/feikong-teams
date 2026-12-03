package remote

import (
	"context"
	"errors"
	"net"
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
