package remote

import (
	"context"
	"errors"
	"os"
	"slices"

	domain "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
)

// connectionPath 按主机绑定的路线展开共享前缀，拒绝循环、重复端点与相互矛盾的顺序。
func connectionPath(host string, inv domain.OwnerInventory) ([]string, error) {
	routes := map[string][]string{}
	for _, r := range inv.Routes {
		for _, t := range r.Targets {
			routes[t] = r.Prefix
		}
	}
	addresses := map[string]string{}
	for _, h := range inv.Hosts {
		addresses[h.ID] = canonicalEndpoint(h.Address)
	}
	ordered := []string{}
	visiting := map[string]bool{}
	positions := map[string]int{}
	used := map[string]bool{}
	var visit func(string) error
	visit = func(id string) error {
		if _, ok := positions[id]; ok {
			return nil
		}
		if visiting[id] || len(visiting) >= 33 || addresses[id] == "" {
			return ErrRouteInput
		}
		visiting[id] = true
		previous := -1
		for _, jump := range routes[id] {
			if err := visit(jump); err != nil {
				return err
			}
			if positions[jump] <= previous {
				return ErrRouteInput
			}
			previous = positions[jump]
		}
		delete(visiting, id)
		if used[addresses[id]] || len(ordered) >= 33 {
			return ErrRouteInput
		}
		positions[id] = len(ordered)
		used[addresses[id]] = true
		ordered = append(ordered, id)
		return nil
	}
	err := visit(host)
	return ordered, err
}

// SaveHostConnection 将主机地址及有序跳板作为一次编辑保存。共享旧路线只解绑当前目标。
func (c *Catalog) SaveHostConnection(ctx context.Context, h domain.Host, previous string, jumps []string, revision string) error {
	if !resourceID.MatchString(h.ID) || len(jumps) > 32 {
		return ErrRouteInput
	}
	address, err := normalizeHostAddress(h.Address)
	if err != nil {
		return err
	}
	h.Address = address
	c.mu.Lock()
	defer c.mu.Unlock()
	inv, err := c.store.OwnerInventory(ctx)
	if err != nil {
		return err
	}
	index := slices.IndexFunc(inv.Hosts, func(v domain.ManagedHost) bool { return v.ID == h.ID })
	if index < 0 {
		if previous != "" {
			return port.ErrDenied
		}
		inv.Hosts = append(inv.Hosts, domain.ManagedHost{Host: h})
	} else {
		if previous != inv.Hosts[index].Address {
			return port.ErrDenied
		}
		inv.Hosts[index].Address = address
	}
	var old domain.Route
	for i, r := range inv.Routes {
		if slices.Contains(r.Targets, h.ID) {
			old = r
			inv.Routes[i].Targets = slices.DeleteFunc(slices.Clone(r.Targets), func(id string) bool { return id == h.ID })
			break
		}
	}
	if revision != old.Revision {
		return port.ErrDenied
	}
	inv.Routes = append(inv.Routes, domain.Route{Targets: []string{h.ID}, Prefix: jumps})
	if _, err := connectionPath(h.ID, inv); err != nil {
		return err
	}
	// 地址或上游变化也要保持所有依赖目标的路径有效。
	for _, r := range inv.Routes {
		if slices.Contains(r.Prefix, h.ID) {
			for _, target := range r.Targets {
				if _, err := connectionPath(target, inv); err != nil {
					return err
				}
			}
		}
	}
	if previous == address && slices.Equal(old.Prefix, jumps) && !(old.ID != "" && len(jumps) == 0) {
		return nil
	}
	if err := c.store.SaveHostConnection(ctx, h, previous, jumps, revision); err != nil {
		return err
	}
	c.invalidateProbe(h.ID, "")
	if old.ID != "" {
		c.cancelRoute(old.ID, []string{h.ID})
	}
	for read := range c.active {
		if read.host == h.ID || slices.ContainsFunc(read.prefix, func(n domain.RouteNodeFacts) bool { return n.ID == h.ID }) {
			read.cancel(port.ErrDenied)
		}
	}
	return nil
}

// browserLogins 逐主机选择登录材料，目标的表单密码仅提交给最后一跳。
func (p *ManualProbe) browserLogins(ctx context.Context, req probeRequest, ids []string, nodes []domain.RouteNodeFacts, logins map[string]port.ProbeLogin) error {
	if len(ids) != len(nodes) || len(ids) == 0 {
		return ErrRouteInput
	}
	for id, login := range req.jumps {
		if !slices.Contains(ids[:len(ids)-1], id) || !validLoginName(login.Username) || len(login.Password) == 0 || len(login.Password) > 4096 || login.HostKey != "" && !validFingerprint(login.HostKey) {
			return ErrRouteInput
		}
	}
	for i := range nodes {
		n := &nodes[i]
		if n.ID != ids[i] || n.Revoked || n.Address == "" {
			return ErrRouteInput
		}
		for _, pin := range []string{n.BrowserHostKey, n.ReadHostKey} {
			if pin == "" {
				continue
			}
			if n.HostKey != "" && n.HostKey != pin {
				return port.ErrDenied
			}
			n.HostKey = pin
		}
		last := i == len(nodes)-1
		if login, ok := req.jumps[n.ID]; ok {
			if login.Address != n.Address {
				return port.ErrDenied
			}
			if err := applyBrowserPassword(n, login.Username, login.HostKey); err != nil {
				return err
			}
			logins[n.ID] = port.ProbeLogin{Kind: "password", Secret: login.Password}
			continue
		}
		if last && req.direct != nil {
			logins[n.ID] = port.ProbeLogin{Kind: "password", Secret: req.direct.password}
			return applyBrowserPassword(n, req.direct.username, req.direct.hostKey)
		}
		if !last || req.mode == "saved" {
			user, pin, secret, err := p.vault.BrowserPassword(ctx, domain.Host{ID: n.ID, Address: n.Address})
			if err == nil {
				logins[n.ID] = port.ProbeLogin{Kind: "password", Secret: secret}
				if !validFingerprint(pin) || n.HostKey != pin {
					return port.ErrDenied
				}
				n.Username = user
				continue
			}
			if req.mode == "saved" && last || !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		if last && ((req.mode == "vault") != (n.VaultRevision != "")) {
			return ErrRouteInput
		}
		if n.Username == "" || !validFingerprint(n.HostKey) {
			return ErrRouteInput
		}
		if n.VaultRevision != "" {
			login, err := p.unlockLogin(ctx, *n, req.vaultKey)
			if err != nil {
				return err
			}
			logins[n.ID] = login
		} else if !validFingerprint(n.Identity) {
			return ErrRouteInput
		}
	}
	return nil
}

func applyBrowserPassword(n *domain.RouteNodeFacts, user, pin string) error {
	if n.HostKey != "" && pin != "" && n.HostKey != pin {
		return port.ErrDenied
	}
	n.Username = user
	if n.HostKey == "" {
		n.HostKey = pin
	}
	return nil
}
