package remote

import (
	"context"
	"errors"
	"slices"
	"time"

	domain "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
)

type browserKey struct{ scope, host string }
type browserLease struct {
	files               port.BrowserFiles
	address, credential string
	touched             time.Time
	timer               *time.Timer
}
type browserScopeKey struct{}

// WithBrowserScope 将交互请求绑定到服务端从登录 Cookie 和浏览器随机值派生的标识。
func WithBrowserScope(ctx context.Context, scope string) context.Context {
	return context.WithValue(ctx, browserScopeKey{}, scope)
}

// ErrConnectFirst 表示用户已有工作空间权限，需要连接远端服务器才能读取文件。
var ErrConnectFirst = errors.New("workspace requires an interactive SSH connection")

// ErrBrowserRoute 表示此主机的工作空间必须按已绑定的路线连接。
var ErrBrowserRoute = errors.New("workspace host has a configured route")

const browserIdle = 15 * time.Minute

// 调用者持有目录锁。到期回调核对租约本身，避免误关同一主机的新连接。
func (c *Catalog) installBrowser(key browserKey, node domain.RouteNodeFacts, files port.BrowserFiles) {
	c.dropBrowser(key, ErrConnectFirst)
	lease := &browserLease{files: files, address: node.Address, credential: node.CredentialID, touched: time.Now()}
	c.browsers[key] = lease
	lease.timer = time.AfterFunc(browserIdle, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.browsers[key] != lease {
			return
		}
		if remaining := time.Until(lease.touched.Add(browserIdle)); remaining > 0 {
			lease.timer.Reset(remaining)
			return
		}
		c.dropBrowser(key, ErrConnectFirst)
	})
	go func() {
		<-files.Done()
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.browsers[key] == lease {
			c.dropBrowser(key, ErrConnectFirst)
		}
	}()
}
func (c *Catalog) dropBrowser(key browserKey, cause error) {
	if lease := c.browsers[key]; lease != nil {
		delete(c.browsers, key)
		lease.timer.Stop()
		for read := range c.active {
			if read.browser == lease {
				read.cancel(cause)
			}
		}
		lease.files.Close()
	}
}

// DisconnectBrowser 释放当前浏览器的指定主机连接，host 为空时释放此浏览器的全部连接。
func (c *Catalog) DisconnectBrowser(scope, host string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for key := range c.browsers {
		if key.scope == scope && (host == "" || key.host == host) {
			c.dropBrowser(key, ErrConnectFirst)
		}
	}
	for probe := range c.probes {
		if probe.browser == scope && scope != "" && (host == "" || probe.nodes[0].ID == host) {
			probe.cancel(port.ErrDenied)
		}
	}
}

// ConnectedHosts 返回此浏览器当前可复用的直连主机。
func (c *Catalog) ConnectedHosts(scope string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	hosts := []string{}
	for key := range c.browsers {
		if key.scope == scope {
			hosts = append(hosts, key.host)
		}
	}
	slices.Sort(hosts)
	return hosts
}

// 必须持有目录锁；所有连接方式都通过同一工作空间授权查询，保存的路线优先。
func (c *Catalog) fileTarget(ctx context.Context, id string, chain []domain.Principal, browser bool) (domain.ReadTarget, *browserLease, error) {
	scope, interactive := ctx.Value(browserScopeKey{}).(string)
	agentCall := len(chain) > 1
	access, _ := ctx.Value(callerKey{}).(callerAccess)
	if !browser || !interactive || agentCall && len(access.connections) == 0 {
		target, err := c.store.ReadTarget(ctx, id, chain)
		return target, nil, err
	}
	target, err := c.store.BrowserReadTarget(ctx, id, chain[0])
	if err != nil {
		return target, nil, err
	}
	if target.RouteID == "" {
		key := browserKey{scope, target.Workspace.HostID}
		if lease := c.browsers[key]; lease != nil && lease.address == target.Address && (!agentCall || lease == access.connections[key]) {
			if time.Since(lease.touched) < browserIdle {
				lease.touched = time.Now()
				return target, lease, nil
			}
			c.dropBrowser(key, ErrConnectFirst)
		}
	}
	// 缓存的跳板和后台身份仍须校验用户与智能体的完整授权链。
	if agentCall {
		target, err := c.store.ReadTarget(ctx, id, chain)
		return target, nil, err
	}
	if target.Profile.Username == "" {
		return target, nil, ErrConnectFirst
	}
	return target, nil, nil
}

// BrowserCommandActivity 查询该管理员此次浏览器连接的命令快照，轮询不延长租约。
func (c *Catalog) BrowserCommandActivity(ctx context.Context, scope, id, after string) (*domain.TerminalSnapshot, error) {
	user := port.AdminAuditActor(ctx)
	if user.Kind != "user" || !validPrincipal(user) || !resourceID.MatchString(id) || scope == "" {
		return nil, port.ErrDenied
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	target, err := c.store.BrowserReadTarget(ctx, id, user)
	if err != nil {
		return nil, err
	}
	lease := c.browsers[browserKey{scope, target.Workspace.HostID}]
	if lease == nil || target.RouteID != "" || lease.address != target.Address || time.Since(lease.touched) >= browserIdle {
		return nil, ErrConnectFirst
	}
	result := lease.files.CommandActivity(target.Workspace, after)
	return &result, nil
}
