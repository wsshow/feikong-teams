// Package remote 提供远程资源目录和跨入口权限用例。
package remote

import (
	"context"
	"errors"
	domain "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
	"fkteams/internal/runtime/resources"
	"net"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
)

// Catalog 由应用实例持有，管理操作仅交给本地管理员入口。
type Catalog struct {
	edits              resources.KeyedLocks
	store              port.Catalog
	reader             port.FileReader
	mu                 sync.Mutex
	browsers           map[browserKey]*browserLease
	probes             map[*activeProbe]struct{}
	invalidatePrefixes func(string, string)
	active             map[*fileRead]struct{}
}

// NewCatalog 绑定实例级目录存储。
func NewCatalog(store port.Catalog, reader port.FileReader) *Catalog {
	return &Catalog{browsers: make(map[browserKey]*browserLease), store: store, reader: reader, active: make(map[*fileRead]struct{}), probes: make(map[*activeProbe]struct{})}
}

var resourceID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)
var hostnameLabel = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

func validHost(name string) bool {
	if net.ParseIP(name) != nil {
		return true
	}
	name = strings.TrimSuffix(name, ".")
	if name == "" || len(name) > 253 {
		return false
	}
	for _, part := range strings.Split(name, ".") {
		if !hostnameLabel.MatchString(part) {
			return false
		}
	}
	return true
}

// CreateHost 登记稳定的主机身份，拒绝覆盖已有 ID。
func (c *Catalog) CreateHost(ctx context.Context, h domain.Host) error {
	if !resourceID.MatchString(h.ID) {
		return errors.New("invalid host ID")
	}
	address, err := normalizeHostAddress(h.Address)
	if err != nil {
		return err
	}
	h.Address = address
	return c.store.CreateHost(ctx, h)
}

func normalizeHostAddress(address string) (string, error) {
	host, portText, err := net.SplitHostPort(address)
	if err != nil || !validHost(host) {
		return "", errors.New("expected hostname or IP and port")
	}
	n, err := strconv.ParseUint(portText, 10, 16)
	if err != nil || n == 0 {
		return "", errors.New("invalid port")
	}
	return net.JoinHostPort(host, strconv.FormatUint(n, 10)), nil
}

// UpdateHostAddress 更换服务器地址时验证既有路线、中断旧连接，并保留固定的主机指纹。
func (c *Catalog) UpdateHostAddress(ctx context.Context, id, previous, address string) error {
	if !resourceID.MatchString(id) || previous == "" {
		return errors.New("invalid host")
	}
	address, err := normalizeHostAddress(address)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	snapshot, err := c.store.OwnerInventory(ctx)
	if err != nil {
		return err
	}
	for _, route := range snapshot.Routes {
		members := append(slices.Clone(route.Prefix), route.Targets...)
		if !slices.Contains(members, id) {
			continue
		}
		for _, h := range snapshot.Hosts {
			if h.ID != id && slices.Contains(members, h.ID) && canonicalEndpoint(address) == canonicalEndpoint(h.Address) {
				return ErrRouteInput
			}
		}
	}
	if err := c.store.UpdateHostAddress(ctx, id, previous, address); err != nil {
		return err
	}
	c.invalidateProbe(id, "")
	for read := range c.active {
		if read.host == id || slices.ContainsFunc(read.prefix, func(n domain.RouteNodeFacts) bool { return n.ID == id }) {
			read.cancel(port.ErrDenied)
		}
	}
	return nil
}

// Hosts 列出管理目录中的主机。
func (c *Catalog) Hosts(ctx context.Context) ([]domain.Host, error) { return c.store.Hosts(ctx) }

// DeleteHost 删除未被工作空间引用的主机。
func (c *Catalog) DeleteHost(ctx context.Context, id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.store.DeleteHost(ctx, id); err != nil {
		return err
	}
	c.invalidateProbe(id, "")
	return nil
}

// RemoveConnection 移除已确认的连接及遗留目录登记，并中止使用旧连接的读取。
func (c *Catalog) RemoveConnection(ctx context.Context, host domain.Host) error {
	if !resourceID.MatchString(host.ID) || host.Address == "" {
		return errors.New("invalid host")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	spaces, err := c.store.Workspaces(ctx, nil)
	if err != nil {
		return err
	}
	spaces = slices.DeleteFunc(spaces, func(w domain.Workspace) bool { return w.HostID != host.ID })
	if err := c.store.RemoveConnection(ctx, host, spaces); err != nil {
		return err
	}
	c.invalidateProbe(host.ID, "")
	for read := range c.active {
		if read.host == host.ID {
			read.cancel(port.ErrDenied)
		}
	}
	return nil
}

// CreateWorkspace 将新工作空间绑定到规范的远端绝对路径。
func (c *Catalog) CreateWorkspace(ctx context.Context, w domain.Workspace) error {
	return c.createWorkspace(ctx, w, nil)
}

// CreatePersonalWorkspace 将新工作空间和登录用户的读取授权一起保存。
func (c *Catalog) CreatePersonalWorkspace(ctx context.Context, w domain.Workspace, user domain.Principal) error {
	if user.Kind != "user" || !validPrincipal(user) {
		return port.ErrDenied
	}
	return c.createWorkspace(ctx, w, &user)
}

func (c *Catalog) createWorkspace(ctx context.Context, w domain.Workspace, reader *domain.Principal) error {
	if !resourceID.MatchString(w.ID) || !resourceID.MatchString(w.HostID) {
		return errors.New("invalid resource ID")
	}
	if !path.IsAbs(w.Root) || path.Clean(w.Root) != w.Root || len(w.Root) > 4096 || strings.Contains(w.Root, "\\") || strings.IndexFunc(w.Root, unicode.IsControl) >= 0 {
		return errors.New("expected canonical absolute remote path")
	}
	return c.store.CreateWorkspace(ctx, w, reader)
}

// DeleteWorkspace 原子删除工作空间及其授权。
func (c *Catalog) DeleteWorkspace(ctx context.Context, id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.store.DeleteWorkspace(ctx, id); err != nil {
		return err
	}
	for r := range c.active {
		if r.workspace == id {
			r.cancel(port.ErrDenied)
		}
	}
	return nil
}

func validPrincipal(p domain.Principal) bool {
	return (p.Kind == "user" || p.Kind == "agent" || p.Kind == "client") && p.ID != "" && len(p.ID) <= 128 && strings.TrimSpace(p.ID) == p.ID && strings.IndexFunc(p.ID, unicode.IsControl) < 0
}

// SetReadGrant 增加或撤销主体对工作空间的显式读取授权。
func (c *Catalog) SetReadGrant(ctx context.Context, id string, p domain.Principal, allow bool) error {
	return c.setReadGrant(ctx, domain.LocalAdmin(), id, p, allow)
}

// SetManager 由本机管理员授权或撤销某个 Web 用户管理读取权限的能力。
func (c *Catalog) SetManager(ctx context.Context, id string, allow bool) error {
	if !validPrincipal(domain.Principal{Kind: "user", ID: id}) {
		return errors.New("invalid manager identity")
	}
	return c.store.SetManager(ctx, id, allow)
}

// ManageReadGrant 以已认证的 Web 用户身份申请修改资源授权。
func (c *Catalog) ManageReadGrant(ctx context.Context, actor domain.Principal, id string, p domain.Principal, allow bool) error {
	if actor.Kind != "user" || !validPrincipal(actor) {
		return port.ErrDenied
	}
	return c.setReadGrant(ctx, actor, id, p, allow)
}

// ErrInvalidGrant 表示无效的工作空间或权限主体。
var ErrInvalidGrant = errors.New("invalid workspace or principal")

func (c *Catalog) setReadGrant(ctx context.Context, actor domain.Principal, id string, p domain.Principal, allow bool) error {
	if !resourceID.MatchString(id) || !validPrincipal(p) {
		return ErrInvalidGrant
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.store.SetReadGrant(ctx, actor, id, p, allow); err != nil {
		return err
	}
	if !allow {
		for r := range c.active {
			if r.workspace == id && slices.Contains(r.chain, p) {
				r.cancel(port.ErrDenied)
			}
		}
	}
	return nil
}

// Inventory 返回本地管理员可见的全部工作空间。
func (c *Catalog) Inventory(ctx context.Context) ([]domain.Workspace, error) {
	return c.store.Workspaces(ctx, nil)
}

// Visible 返回调用主体及所有受委派主体读取授权的交集。
func (c *Catalog) Visible(ctx context.Context, chain []domain.Principal) ([]domain.Workspace, error) {
	if !validChain(chain) {
		return nil, port.ErrDenied
	}
	return c.store.Workspaces(ctx, chain)
}

func validChain(chain []domain.Principal) bool {
	if len(chain) == 0 || len(chain) > 32 {
		return false
	}
	for _, p := range chain {
		if !validPrincipal(p) {
			return false
		}
	}
	return true
}

// AuditBefore 向本地管理员返回指定游标之前的一页审计。
func (c *Catalog) AuditBefore(ctx context.Context, before int64) ([]domain.AuditEntry, error) {
	if before < 0 {
		return nil, errors.New("invalid audit cursor")
	}
	return c.store.AuditBefore(ctx, before)
}

// ManagedGrants 查询指定 Web 用户有权管理的工作空间和读取授权。
func (c *Catalog) ManagedGrants(ctx context.Context, actor domain.Principal) ([]domain.WorkspaceGrants, error) {
	if actor.Kind != "user" || !validPrincipal(actor) {
		return nil, port.ErrDenied
	}
	return c.store.ManagedGrants(ctx, actor)
}

// OwnerInventory 返回所有者管理所需的资源、授权及凭据元数据。
func (c *Catalog) OwnerInventory(ctx context.Context) (domain.OwnerInventory, error) {
	return c.store.OwnerInventory(ctx)
}

// HostAuditBefore 按主机筛选操作记录；空标识保留实例审计入口。
func (c *Catalog) HostAuditBefore(ctx context.Context, host string, before int64) ([]domain.AuditEntry, error) {
	if host == "" {
		return c.AuditBefore(ctx, before)
	}
	if !resourceID.MatchString(host) || before < 0 {
		return nil, ErrRouteInput
	}
	return c.store.HostAuditBefore(ctx, host, before)
}
