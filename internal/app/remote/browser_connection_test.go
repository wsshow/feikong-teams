package remote

import (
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
