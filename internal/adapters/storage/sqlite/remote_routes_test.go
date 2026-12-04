package sqlite

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	app "fkteams/internal/app/remote"
	domain "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
)

func TestRoutePersistenceAndVersionFence(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "catalog")
	db, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	c := app.NewCatalog(db, nil)
	fp := "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	for _, id := range []string{"first", "second", "target", "other"} {
		if err := c.CreateHost(ctx, domain.Host{ID: id, Address: id + ".example:22"}); err != nil {
			t.Fatal(err)
		}
		if err := c.SetReadProfile(ctx, id, domain.ReadProfile{Username: "reader", HostKey: fp, Identity: fp}); err != nil {
			t.Fatal(err)
		}
	}
	r := domain.Route{ID: "build", MaxJumps: 2, Prefix: []string{"second", "first"}, Targets: []string{"target", "other"}}
	if err := c.SaveRoute(ctx, r); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	c = app.NewCatalog(db, nil)
	inventory, err := c.OwnerInventory(ctx)
	if err != nil || len(inventory.Routes) != 1 || !slices.Equal(inventory.Routes[0].Prefix, r.Prefix) || !slices.Equal(inventory.Routes[0].Targets, r.Targets) {
		t.Fatal("route did not survive restart", err)
	}
	r = inventory.Routes[0]
	if c.DeleteHost(ctx, "first") == nil {
		t.Fatal("deleted bound jump")
	}
	conflicting := domain.Route{ID: "alternative", Targets: []string{"other"}}
	if c.SaveRoute(ctx, conflicting) == nil {
		t.Fatal("rebound target without updating original route")
	}
	if _, err := db.Route(ctx, "alternative"); err == nil {
		t.Fatal("partial route persisted")
	}
	transport := &blockedProbe{entered: make(chan struct{})}
	probe := app.NewManualProbe(c, transport, db)
	timeout, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	if _, err := probe.VerifyRoute(timeout, "", r.ID, r.Revision, []string{"first"}, nil); !errors.Is(err, port.ErrDenied) {
		t.Fatal("target binding ignored")
	}
	outcome := make(chan error, 1)
	go func() { _, err := probe.VerifyRoute(timeout, "", r.ID, r.Revision, r.Targets[:1], nil); outcome <- err }()
	select {
	case <-transport.entered:
	case <-timeout.Done():
		t.Fatal("saved route did not start")
	}
	r.Prefix = []string{"first"}
	if err := c.SaveRoute(ctx, r); err != nil {
		t.Fatal(err)
	}
	if err := <-outcome; !errors.Is(err, port.ErrDenied) {
		t.Fatal("old verification remained valid")
	}
	if _, err := probe.VerifyRoute(ctx, "", r.ID, r.Revision, r.Targets[:1], nil); !errors.Is(err, port.ErrDenied) {
		t.Fatal("verified obsolete revision")
	}
	if c.DeleteRoute(ctx, r.ID, r.Revision) == nil || c.SaveRoute(ctx, r) == nil {
		t.Fatal("stale write accepted")
	}
	updated, err := db.Route(ctx, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteRoute(ctx, r.ID, updated.Revision); err != nil {
		t.Fatal(err)
	}
	if err := c.DeleteHost(ctx, "first"); err != nil {
		t.Fatal(err)
	}
}

func TestRoutedReadDropsBytesAfterChangingJumpIdentity(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "catalog"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	reader := delayedReader{started: make(chan string, 1)}
	c := app.NewCatalog(db, reader)
	fp := "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	for _, id := range []string{"jump", "target"} {
		if err := c.CreateHost(ctx, domain.Host{ID: id, Address: id + ".example:22"}); err != nil {
			t.Fatal(err)
		}
		if err := c.SetReadProfile(ctx, id, domain.ReadProfile{Username: "reader", HostKey: fp, Identity: fp}); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.SaveRoute(ctx, domain.Route{ID: "route", Prefix: []string{"jump"}, MaxJumps: 1, Targets: []string{"target"}}); err != nil {
		t.Fatal(err)
	}
	if err := c.CreateWorkspace(ctx, domain.Workspace{ID: "docs", HostID: "target", Root: "/docs"}); err != nil {
		t.Fatal(err)
	}
	user := domain.Principal{Kind: "user", ID: "reader"}
	if err := c.SetReadGrant(ctx, "docs", user, true); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ReadFile(ctx, []domain.Principal{user}, "docs", "one"); !errors.Is(err, port.ErrDenied) {
		t.Fatal("noninteractive read acquired browser route")
	}
	outcome := make(chan error, 1)
	go func() {
		b, err := c.ReadBrowserFile(ctx, user, "docs", "one")
		if len(b) > 0 {
			t.Error("released stale bytes")
		}
		outcome <- err
	}()
	select {
	case <-reader.started:
	case <-ctx.Done():
		t.Fatal("read did not start")
	}
	if err := c.SetReadProfile(ctx, "jump", domain.ReadProfile{Username: "new", HostKey: fp, Identity: fp}); err != nil {
		t.Fatal(err)
	}
	if err := <-outcome; !errors.Is(err, port.ErrDenied) {
		t.Fatal("read survived jump replacement")
	}
}

func TestHostConnectionDetachesOneSharedTargetAtomically(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "hosts.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	c := app.NewCatalog(db, nil)
	for _, id := range []string{"first", "second", "one", "two"} {
		if err := c.CreateHost(ctx, domain.Host{ID: id, Address: id + ":22"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.SaveRoute(ctx, domain.Route{ID: "shared", Prefix: []string{"first"}, MaxJumps: 1, Targets: []string{"one", "two"}}); err != nil {
		t.Fatal(err)
	}
	old, err := db.Route(ctx, "shared")
	if err != nil {
		t.Fatal(err)
	}
	one := domain.Host{ID: "one", Address: "new-one:22"}
	if err := db.SaveHostConnection(ctx, one, "one:22", []string{"missing"}, old.Revision); err == nil {
		t.Fatal("invalid jump accepted")
	}
	if err := c.SaveHostConnection(ctx, one, "one:22", []string{"second"}, old.Revision); err != nil {
		t.Fatal(err)
	}
	inv, err := c.OwnerInventory(ctx)
	if err != nil || len(inv.Routes) != 2 {
		t.Fatal("expected separate routes", err)
	}
	for _, r := range inv.Routes {
		if r.Revision == old.Revision {
			t.Fatal("stale revision")
		}
		if r.ID == "shared" {
			if !slices.Equal(r.Targets, []string{"two"}) || !slices.Equal(r.Prefix, []string{"first"}) {
				t.Fatal("other target route changed")
			}
		} else if !slices.Equal(r.Targets, []string{"one"}) || !slices.Equal(r.Prefix, []string{"second"}) {
			t.Fatal("edited target missing its own route")
		}
	}
}
