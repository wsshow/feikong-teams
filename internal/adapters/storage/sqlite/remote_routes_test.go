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
