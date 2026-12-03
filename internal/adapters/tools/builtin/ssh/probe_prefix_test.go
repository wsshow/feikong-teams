package ssh

import (
	"context"
	"crypto/rand"
	"sync"
	"testing"
	"time"

	domain "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
)

func TestProbePrefixLeaseLifetime(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pw := rand.Text()
	_, signer := testReadIdentity(t)
	a := startProbeHost(t, "a", signer, nil, nil, pw)
	b := startProbeHost(t, "b", signer, nil, nil, pw)
	middle := startProbeHost(t, "middle", signer, []string{a.node.Address, b.node.Address}, nil, pw)
	root := startProbeHost(t, "root", signer, []string{middle.node.Address}, nil, pw)
	probe := NewSharedManualProbe()
	defer probe.Close()
	logins := map[string]port.ProbeLogin{}
	for _, h := range []*testProbeHost{root, middle, a, b} {
		logins[h.node.ID] = port.ProbeLogin{Kind: "password", Secret: []byte(pw)}
	}
	run := func(scope string, target *testProbeHost) domain.ProbeResult {
		return probe.CheckSession(ctx, scope, []domain.RouteNodeFacts{root.node, middle.node, target.node}, 2, logins)
	}
	check := func(r domain.ProbeResult, rootReused, middleReused bool) {
		t.Helper()
		if r.Targets[0].Status != "verified" || r.Targets[0].Reused || r.Prefix[0].Reused != rootReused || r.Prefix[1].Reused != middleReused {
			t.Fatal(r)
		}
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	for _, target := range []*testProbeHost{a, b} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			r := run("first", target)
			if r.Targets[0].Status != "verified" {
				t.Error(r)
			}
		}()
	}
	close(start)
	wg.Wait()
	if root.accepts.Load() != 1 || middle.accepts.Load() != 1 {
		t.Fatal("concurrent requests opened duplicate handshakes")
	}
	check(run("first", b), true, true)
	check(run("second", b), false, false)
	probe.Invalidate("middle", "")
	check(run("first", a), true, false)
	probe.ReleaseSession("first")
	check(run("first", a), false, false)
	check(run("second", a), true, false)
	if a.accepts.Load()+b.accepts.Load() != 7 {
		t.Fatal("target reused")
	}
}

func TestPrefixIdleExpiryAndShutdown(t *testing.T) {
	pw := rand.Text()
	_, signer := testReadIdentity(t)
	leaf := startProbeHost(t, "leaf", signer, nil, nil, pw)
	root := startProbeHost(t, "root", signer, []string{leaf.node.Address}, nil, pw)
	probe := NewSharedManualProbe()
	probe.pool.idle = 30 * time.Millisecond
	defer probe.Close()
	logins := map[string]port.ProbeLogin{}
	for _, h := range []*testProbeHost{root, leaf} {
		logins[h.node.ID] = port.ProbeLogin{Kind: "password", Secret: []byte(pw)}
	}
	run := func() domain.ProbeResult {
		return probe.CheckSession(context.Background(), "scope", []domain.RouteNodeFacts{root.node, leaf.node}, 1, logins)
	}
	if r := run(); r.Targets[0].Status != "verified" {
		t.Fatal(r)
	}
	limit := time.After(2 * time.Second)
	for {
		probe.pool.mu.Lock()
		n := len(probe.pool.entries)
		probe.pool.mu.Unlock()
		if n == 0 {
			break
		}
		select {
		case <-limit:
			t.Fatal("idle lease survived")
		case <-time.After(time.Millisecond):
		}
	}
	if r := run(); r.Targets[0].Status != "verified" || r.Prefix[0].Reused || root.accepts.Load() != 2 {
		t.Fatal(r)
	}
	probe.Close()
	if r := run(); r.Targets[0].Status != "skipped" || root.accepts.Load() != 2 {
		t.Fatal(r)
	}
}
