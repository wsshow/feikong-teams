package remote

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

	domain "fkteams/internal/domain/remote"
	"fkteams/internal/domain/session"
	port "fkteams/internal/ports/remote"
)

type idleTestFiles struct {
	port.BrowserFiles
	closed chan struct{}
	once   sync.Once
}

func (f *idleTestFiles) Close()                { f.once.Do(func() { close(f.closed) }) }
func (f *idleTestFiles) Done() <-chan struct{} { return f.closed }

func TestIdleBrowserConnectionClosesOnlyItsOwnLease(t *testing.T) {
	c := NewCatalog(nil, nil)
	key := browserKey{scope: "first", host: "server"}
	otherKey := browserKey{scope: "second", host: "server"}
	a := &idleTestFiles{closed: make(chan struct{})}
	b := &idleTestFiles{closed: make(chan struct{})}
	c.mu.Lock()
	c.installBrowser(key, domain.RouteNodeFacts{}, a)
	c.installBrowser(otherKey, domain.RouteNodeFacts{}, b)
	c.browsers[key].touched = time.Now().Add(-browserIdle)
	c.browsers[key].timer.Reset(0)
	c.mu.Unlock()
	defer c.DisconnectBrowser(otherKey.scope, "")
	select {
	case <-a.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("idle SSH connection was not closed")
	}
	if len(c.ConnectedHosts(key.scope)) != 0 || len(c.ConnectedHosts(otherKey.scope)) != 1 {
		t.Fatal("idle expiration affected the wrong browser session")
	}
}

type connectedWorkspaceStore struct {
	port.Catalog
	target domain.ReadTarget
}

func (s connectedWorkspaceStore) Workspaces(_ context.Context, chain []domain.Principal) ([]domain.Workspace, error) {
	if len(chain) == 1 {
		return []domain.Workspace{s.target.Workspace}, nil
	}
	return []domain.Workspace{}, nil
}
func (s connectedWorkspaceStore) BrowserReadTarget(context.Context, string, domain.Principal) (domain.ReadTarget, error) {
	return s.target, nil
}
func (s connectedWorkspaceStore) ReadTarget(context.Context, string, []domain.Principal) (domain.ReadTarget, error) {
	return domain.ReadTarget{}, port.ErrDenied
}

func TestAgentBrowserAccessEndsWithOriginalLeaseAndTurn(t *testing.T) {
	ctx := context.Background()
	w := domain.Workspace{ID: "docs", HostID: "server", Root: "/docs"}
	c := NewCatalog(connectedWorkspaceStore{target: domain.ReadTarget{Workspace: w, Address: "server:22"}}, nil)
	key := browserKey{scope: "browser", host: w.HostID}
	connect := func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.installBrowser(key, domain.RouteNodeFacts{Address: "server:22"}, &idleTestFiles{closed: make(chan struct{})})
	}
	connect()
	defer c.DisconnectBrowser(key.scope, "")
	bind := func() context.Context {
		return WithDirectAccess(WithBrowserScope(ctx, key.scope), c, "operator", "assistant", func() bool { return true })
	}
	check := func(ctx context.Context, want bool) {
		t.Helper()
		items, err := AgentWorkspaces(ctx, "assistant")
		if err != nil || (len(items) == 1) != want {
			t.Fatalf("unexpected workspace list: %v, %v", items, err)
		}
		_, chain, err := DirectAccess(ctx, "assistant")
		if err != nil {
			t.Fatal(err)
		}
		c.mu.Lock()
		_, lease, err := c.fileTarget(ctx, w.ID, chain, true)
		c.mu.Unlock()
		if (lease != nil) != want || (err == nil) != want {
			t.Fatalf("unexpected lease access: %v", err)
		}
	}
	first := bind()
	owner := WithBrowserEditOwner(first, nil)
	if len(AgentConnectedHosts(first, "assistant")) != 0 || len(AgentConnectedHosts(owner, "assistant")) != 1 || len(AgentConnectedHosts(owner, "other")) != 0 || len(AgentConnectedHosts(WithoutBrowserConnections(owner), "assistant")) != 0 {
		t.Fatal("host scope leaked outside the owner turn")
	}
	check(first, true)
	check(WithoutBrowserConnections(first), false)
	if _, _, err := DirectAccess(first, "different-agent"); !errors.Is(err, port.ErrDenied) {
		t.Fatal("delegated agent inherited connection")
	}
	connect()
	if len(AgentConnectedHosts(owner, "assistant")) != 0 {
		t.Fatal("turn inherited replacement host lease")
	}
	check(first, false)
	check(bind(), true)
}

type browserEditStore struct {
	connectedWorkspaceStore
	writable bool
}

func (s *browserEditStore) CanEdit(context.Context, string, string) (bool, error) {
	return s.writable, nil
}

func (s *browserEditStore) SetEditGrant(_ context.Context, _, _ string, allow bool) error {
	s.writable = allow
	return nil
}

func TestAgentTextGrantRequiresCurrentBrowserOwner(t *testing.T) {
	w := domain.Workspace{ID: "docs", HostID: "host", Root: "/docs"}
	store := &browserEditStore{connectedWorkspaceStore: connectedWorkspaceStore{target: domain.ReadTarget{Workspace: w, Address: "host:22"}}}
	c := NewCatalog(store, nil)
	key := browserKey{scope: "browser", host: w.HostID}
	c.mu.Lock()
	c.installBrowser(key, domain.RouteNodeFacts{Address: "host:22"}, &idleTestFiles{closed: make(chan struct{})})
	c.mu.Unlock()
	defer c.DisconnectBrowser(key.scope, "")
	ctx := WithDirectAccess(WithBrowserScope(context.Background(), key.scope), c, "operator", session.AssistantAgent, func() bool { return true })
	unexpected := func(context.Context, domain.Workspace, bool) bool {
		t.Fatal("unexpected edit grant prompt")
		return false
	}
	if err := c.WriteAgentText(ctx, session.AssistantAgent, w.ID, "index.html", "html", "", unexpected); !errors.Is(err, ErrTextReadOnly) {
		t.Fatalf("unexpected non-owner result: %v", err)
	}
	owner := WithBrowserEditOwner(ctx, nil)
	if err := c.WriteAgentText(WithoutBrowserConnections(owner), session.AssistantAgent, w.ID, "index.html", "html", "", unexpected); !errors.Is(err, port.ErrDenied) {
		t.Fatalf("queued turn retained permission: %v", err)
	}
	err := c.WriteAgentText(owner, session.AssistantAgent, w.ID, "index.html", "html", "", func(ctx context.Context, space domain.Workspace, grant bool) bool {
		if space != w || !grant {
			t.Fatal("incorrect scope for first write")
		}
		if err := c.SetEditGrant(ctx, w.ID, "operator", false); err != nil {
			t.Fatal(err)
		}
		return true
	})
	if !errors.Is(err, port.ErrDenied) || store.writable {
		t.Fatalf("stale confirmation reopened edit access: %v", err)
	}
}

func TestConcurrentBrowserLoginReservesPerHostCapacity(t *testing.T) {
	c := NewCatalog(nil, nil)
	request := func(id string) probeRequest { return probeRequest{browser: "browser", targets: []string{id}} }
	c.probes[&activeProbe{browser: "browser", nodes: []domain.RouteNodeFacts{{ID: "first"}}}] = struct{}{}
	if !c.canStartProbe(request("other")) || c.canStartProbe(request("first")) {
		t.Fatal("distinct hosts must connect concurrently and duplicate requests must be excluded")
	}
	for i := range 31 {
		c.browsers[browserKey{"other", strconv.Itoa(i)}] = &browserLease{}
	}
	if c.canStartProbe(request("other")) {
		t.Fatal("in-flight connection did not reserve the last slot")
	}
}
