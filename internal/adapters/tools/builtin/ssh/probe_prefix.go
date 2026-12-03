package ssh

import (
	"context"
	"sync"
	"time"

	domain "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
)

// NewSharedManualProbe 创建实例私有的实连验证器，仅缓存已认证的中间跳板。
func NewSharedManualProbe() ManualProbe {
	return ManualProbe{pool: &probePrefixes{entries: make(map[prefixKey]*prefixEntry), idle: 30 * time.Second}}
}

type prefixKey struct {
	scope  string
	parent *prefixEntry
	node   domain.RouteNodeFacts
}
type prefixEntry struct {
	key    prefixKey
	link   probeLink
	ready  chan struct{}
	cancel context.CancelFunc
	status string
	refs   int
	timer  *time.Timer
}
type probePrefixes struct {
	mu      sync.Mutex
	entries map[prefixKey]*prefixEntry
	idle    time.Duration
	closed  bool
	workers sync.WaitGroup
}

func (p *probePrefixes) acquire(ctx context.Context, key prefixKey, login port.ProbeLogin) (*prefixEntry, probeLink, string, bool) {
	p.mu.Lock()
	if p.closed || ctx.Err() != nil || (key.parent != nil && p.entries[key.parent.key] != key.parent) {
		p.mu.Unlock()
		return nil, probeLink{}, "unconfirmed", false
	}
	if e := p.entries[key]; e != nil {
		e.refs++
		if e.timer != nil {
			e.timer.Stop()
			e.timer = nil
		}
		p.mu.Unlock()
		select {
		case <-ctx.Done():
			p.release(e)
			return nil, probeLink{}, "timeout", false
		case <-e.ready:
			p.mu.Lock()
			defer p.mu.Unlock()
			if p.entries[key] != e {
				status := e.status
				if status == "verified" {
					status = "disconnected"
				}
				return nil, probeLink{}, status, false
			}
			return e, e.link, e.status, true
		}
	}
	if len(p.entries) >= 64 {
		p.mu.Unlock()
		return nil, probeLink{}, "capacity", false
	}
	build, cancel := context.WithCancel(ctx)
	e := &prefixEntry{key: key, refs: 1, ready: make(chan struct{}), cancel: cancel}
	p.entries[key] = e
	p.workers.Add(1)
	p.mu.Unlock()
	defer p.workers.Done()
	var upstream probeLink
	if key.parent != nil {
		upstream = key.parent.link
	}
	l, status := authenticateProbeHop(build, key.node, upstream, login)
	cancel()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.entries[key] != e || ctx.Err() != nil {
		if l.client != nil {
			p.closeLinkLocked(l)
		}
		status = "unconfirmed"
	}
	e.status = status
	defer close(e.ready)
	if status != "verified" {
		if p.entries[key] == e {
			delete(p.entries, key)
		}
		return nil, probeLink{}, status, false
	}
	e.link = l
	p.workers.Add(1)
	go func() {
		defer p.workers.Done()
		_ = l.client.Wait()
		p.mu.Lock()
		defer p.mu.Unlock()
		p.removeLocked(e)
	}()
	return e, l, status, false
}

func (p *probePrefixes) release(e *prefixEntry) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.entries[e.key] != e {
		return
	}
	e.refs--
	if e.refs != 0 {
		return
	}
	var timer *time.Timer
	timer = time.AfterFunc(p.idle, func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if e.refs == 0 && e.timer == timer {
			p.removeLocked(e)
		}
	})
	e.timer = timer
}

func (p *probePrefixes) closeLinkLocked(l probeLink) {
	p.workers.Add(1)
	go func() {
		defer p.workers.Done()
		l.close()
	}()
}

func (p *probePrefixes) removeLocked(e *prefixEntry) {
	if p.entries[e.key] != e {
		return
	}
	delete(p.entries, e.key)
	e.cancel()
	if e.timer != nil {
		e.timer.Stop()
	}
	if e.link.client != nil {
		p.closeLinkLocked(e.link)
	}
	for key, child := range p.entries {
		if key.parent == e {
			p.removeLocked(child)
		}
	}
}

// Invalidate 在目录的修改临界区内摘除受影响的前缀。
func (p ManualProbe) Invalidate(host, credential string) {
	if p.pool == nil {
		return
	}
	p.pool.mu.Lock()
	defer p.pool.mu.Unlock()
	for k, e := range p.pool.entries {
		if k.node.ID == host || (credential != "" && k.node.CredentialID == credential) {
			p.pool.removeLocked(e)
		}
	}
}

// ReleaseSession 结束指定管理会话的所有跳板租约。
func (p ManualProbe) ReleaseSession(scope string) {
	if p.pool == nil {
		return
	}
	p.pool.mu.Lock()
	defer p.pool.mu.Unlock()
	for k, e := range p.pool.entries {
		if k.scope == scope {
			p.pool.removeLocked(e)
		}
	}
}

// Close 中止所有在途建连并等待传输退出。
func (p ManualProbe) Close() {
	if p.pool == nil {
		return
	}
	p.pool.mu.Lock()
	p.pool.closed = true
	for _, e := range p.pool.entries {
		p.pool.removeLocked(e)
	}
	p.pool.mu.Unlock()
	p.pool.workers.Wait()
}
