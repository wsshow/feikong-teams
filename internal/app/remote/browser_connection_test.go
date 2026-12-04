package remote

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

	domain "fkteams/internal/domain/remote"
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
	c.installBrowser(key, []domain.RouteNodeFacts{{ID: key.host}}, a)
	c.installBrowser(otherKey, []domain.RouteNodeFacts{{ID: otherKey.host}}, b)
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

func TestAgentBrowserAccessEndsWithOriginalLeaseAndTurn(t *testing.T) {
	ctx := context.Background()
	c := NewCatalog(nil, nil)
	key := browserKey{scope: "browser", host: "server"}
	connect := func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.installBrowser(key, []domain.RouteNodeFacts{{ID: key.host, Address: "server:22"}}, &idleTestFiles{closed: make(chan struct{})})
	}
	connect()
	defer c.DisconnectBrowser(key.scope, "")
	bind := func() context.Context {
		return WithDirectAccess(WithBrowserScope(ctx, key.scope), c, "operator", "assistant", func() bool { return true })
	}
	check := func(ctx context.Context, want bool) {
		t.Helper()
		_, chain, err := DirectAccess(ctx, "assistant")
		if err != nil {
			t.Fatal(err)
		}
		c.mu.Lock()
		_, lease, err := c.connectedHostTarget(ctx, key.host, chain, true)
		c.mu.Unlock()
		if (lease != nil) != want || (err == nil) != want {
			t.Fatalf("unexpected lease access: %v", err)
		}
	}
	first := bind()
	owner := WithBrowserEditOwner(first)
	if len(AgentConnectedHosts(first, "assistant")) != 0 || len(AgentConnectedHosts(owner, "assistant")) != 1 || len(AgentConnectedHosts(owner, "other")) != 0 || len(AgentConnectedHosts(WithoutBrowserConnections(owner), "assistant")) != 0 {
		t.Fatal("host scope leaked outside the owner turn")
	}
	check(owner, true)
	check(WithoutBrowserConnections(first), false)
	if _, _, err := DirectAccess(first, "different-agent"); !errors.Is(err, port.ErrDenied) {
		t.Fatal("delegated agent inherited connection")
	}
	connect()
	if len(AgentConnectedHosts(owner, "assistant")) != 0 {
		t.Fatal("turn inherited replacement host lease")
	}
	check(first, false)
	check(WithBrowserEditOwner(bind()), true)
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
