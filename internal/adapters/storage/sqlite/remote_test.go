package sqlite

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fkteams/internal/domain/event"
	modernsqlite "modernc.org/sqlite"
	"path/filepath"
	"slices"
	"testing"
	"time"

	appremote "fkteams/internal/app/remote"
	domain "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
)

func TestRemoteCatalogIsolationAndRestart(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "db")
	open := func() *Database {
		t.Helper()
		db, err := Open(ctx, dbPath)
		if err != nil {
			t.Fatal(err)
		}
		return db
	}
	db := open()
	defer func() { _ = db.Close() }()
	c := appremote.NewCatalog(db, nil)
	host := domain.Host{ID: "dev", Address: "[::1]:22"}
	ok := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ok(c.CreateHost(ctx, host))
	if c.CreateHost(ctx, host) == nil {
		t.Fatal("overwrote host")
	}
	w := domain.Workspace{ID: "project", HostID: "dev", Root: "/srv/project"}
	ok(c.CreateWorkspace(ctx, w))
	if c.DeleteHost(ctx, "dev") == nil {
		t.Fatal("removed referenced host")
	}
	bob := domain.Principal{Kind: "user", ID: "bob"}
	alice := domain.Principal{Kind: "user", ID: "alice"}
	agent := domain.Principal{Kind: "agent", ID: "alice"}
	visible := func(want []domain.Workspace, chain ...domain.Principal) {
		t.Helper()
		got, err := c.Visible(ctx, chain)
		if err != nil || !slices.Equal(got, want) {
			t.Fatalf("visible(%v)=%v, %v", chain, got, err)
		}
	}
	if _, err := c.Visible(ctx, nil); !errors.Is(err, port.ErrDenied) {
		t.Fatal(err)
	}
	visible(nil, bob)
	ok(c.SetReadGrant(ctx, w.ID, alice, true))
	ok(c.SetReadGrant(ctx, w.ID, alice, true))
	visible([]domain.Workspace{w}, alice)
	visible(nil, alice, agent)
	ok(c.SetReadGrant(ctx, w.ID, agent, true))
	visible([]domain.Workspace{w}, alice, agent)
	visible(nil, bob, agent)
	ok(db.Close())
	db = open()
	c = appremote.NewCatalog(db, nil)
	visible([]domain.Workspace{w}, alice, agent)
	ok(c.SetReadGrant(ctx, w.ID, agent, false))
	visible(nil, alice, agent)
	visible([]domain.Workspace{w}, alice)
	ok(c.DeleteWorkspace(ctx, w.ID))
	ok(c.CreateWorkspace(ctx, w))
	visible(nil, alice)
	ok(c.DeleteWorkspace(ctx, w.ID))
	ok(c.DeleteHost(ctx, "dev"))
}

func TestRemoteCatalogRejectsMalformedResources(t *testing.T) {
	c := appremote.NewCatalog(nil, nil)
	ctx := context.Background()
	for _, addr := range []string{"user:pass@host:22", "host:0", "::1:22", "host/path:22", "host:65536", "host\n:22"} {
		if err := c.CreateHost(ctx, domain.Host{ID: "valid", Address: addr}); err == nil {
			t.Fatal(addr)
		}
	}
	for _, root := range []string{"relative", "/srv/../etc", "/srv/./a", "/a\\b", "/a\x00"} {
		if err := c.CreateWorkspace(ctx, domain.Workspace{ID: "w", HostID: "h", Root: root}); err == nil {
			t.Fatal(root)
		}
	}
	if _, err := c.Visible(ctx, []domain.Principal{{Kind: "admin", ID: "a"}}); !errors.Is(err, port.ErrDenied) {
		t.Fatal(err)
	}
}

func TestRemoteCatalogUpgradeRollback(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "db")
	db, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	// 制造 v1 表名冲突，验证整个 v2 迁移回滚。
	_, err = db.db.Exec("DROP TRIGGER forget_login_on_address; DROP TABLE remote_host_trust; DROP TABLE remote_saved_logins; DROP TABLE remote_build_jobs; DROP TRIGGER job_created; DROP TRIGGER job_transition; DROP TABLE remote_job_history; DROP TABLE remote_job_policy; DROP TRIGGER remote_job_finished; DROP TABLE remote_job_events; DROP TABLE remote_job_deps; DROP TABLE remote_jobs; DROP TABLE remote_batches; DROP TABLE remote_edit_grants; DROP TABLE remote_route_members; DROP TABLE remote_routes; DROP TABLE remote_probe_vault; DROP TABLE remote_read_keys; DROP TABLE remote_grant_managers; DROP TABLE remote_audit; DROP TABLE remote_read_profiles; DROP TABLE remote_agent_credentials; DROP TABLE remote_read_grants; DROP TABLE remote_workspaces; DROP TABLE remote_hosts; CREATE TABLE remote_workspaces (legacy TEXT); INSERT INTO records VALUES('test','old','preserved'); PRAGMA user_version=1")
	if err != nil {
		t.Fatal(err)
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	if broken, err := Open(ctx, path); err == nil {
		broken.Close()
		t.Fatal("accepted incompatible schema")
	}
	raw := sql.OpenDB(&connector{driver: &modernsqlite.Driver{}, dsn: path})
	defer raw.Close()
	var version, n int
	if err := raw.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 1 {
		t.Fatalf("version=%d err=%v", version, err)
	}
	if err := raw.QueryRow("SELECT count(*) FROM sqlite_master WHERE name='remote_hosts'").Scan(&n); err != nil || n != 0 {
		t.Fatalf("partial schema: %d %v", n, err)
	}
	if _, err := raw.Exec("DROP TABLE remote_workspaces"); err != nil {
		t.Fatal(err)
	}
	db, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var payload string
	if err := db.db.QueryRow("SELECT payload FROM records WHERE namespace='test' AND key='old'").Scan(&payload); err != nil || payload != "preserved" {
		t.Fatalf("legacy data: %q %v", payload, err)
	}
}

type delayedReader struct{ started chan string }

func (r delayedReader) ReadFile(ctx context.Context, t domain.ReadTarget, name string) ([]byte, error) {
	r.started <- t.Workspace.ID
	<-ctx.Done()
	return []byte("stale data"), nil
}

func TestRevokingReadDiscardsInFlightBytes(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	reader := delayedReader{started: make(chan string, 1)}
	c := appremote.NewCatalog(db, reader)
	h := domain.Host{ID: "dev", Address: "localhost:22"}
	w := domain.Workspace{ID: "docs", HostID: h.ID, Root: "/srv/docs"}
	alice := domain.Principal{Kind: "user", ID: "alice"}
	chain := []domain.Principal{alice}
	fp := "SHA256:" + base64.RawStdEncoding.EncodeToString(make([]byte, 32))
	for _, err := range []error{c.CreateHost(ctx, h), c.CreateWorkspace(ctx, w), c.SetReadProfile(ctx, h.ID, domain.ReadProfile{Username: "reader", Identity: fp, HostKey: fp}), c.SetReadGrant(ctx, w.ID, alice, true)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	other := domain.Principal{Kind: "user", ID: "other"}
	if _, err = c.ReadFile(ctx, []domain.Principal{other}, w.ID, "one"); !errors.Is(err, port.ErrDenied) {
		t.Fatal(err)
	}
	for _, path := range []string{"../one", "/a", "a/../one", "a\\one", "a:one", "a\x00one"} {
		if _, err = c.ReadFile(ctx, chain, w.ID, path); !errors.Is(err, appremote.ErrInvalidPath) {
			t.Fatalf("invalid path %q: %v", path, err)
		}
	}
	done := make(chan error, 1)
	go func() {
		data, err := c.ReadFile(ctx, chain, w.ID, "one")
		if len(data) != 0 {
			err = errors.New("returned data after revocation")
		}
		done <- err
	}()
	select {
	case <-reader.started:
	case <-time.After(3 * time.Second):
		t.Fatal("read not started")
	}
	if err := c.SetReadGrant(ctx, w.ID, alice, false); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, port.ErrDenied) {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("revoked read blocked")
	}
	if _, err = c.ReadFile(ctx, chain, w.ID, "one"); !errors.Is(err, port.ErrDenied) {
		t.Fatal(err)
	}
}

func TestRemoteAuditAtomicGrantsAndCursor(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	c := appremote.NewCatalog(db, nil)
	p := domain.Principal{Kind: "user", ID: "a"}
	if err := c.CreateHost(ctx, domain.Host{ID: "h", Address: "localhost:22"}); err != nil {
		t.Fatal(err)
	}
	if err := c.CreateWorkspace(ctx, domain.Workspace{ID: "w", HostID: "h", Root: "/docs"}); err != nil {
		t.Fatal(err)
	}
	if err := c.SetReadGrant(ctx, "w", p, true); err != nil {
		t.Fatal(err)
	}
	items, err := c.AuditBefore(ctx, 0)
	if err != nil || len(items) != 3 || items[0].Subject == nil || *items[0].Subject != p || items[0].Action != event.ActionRemoteGrantRead {
		t.Fatalf("audit %v %v", items, err)
	}
	prior, err := c.AuditBefore(ctx, items[0].Sequence)
	if err != nil || len(prior) != 2 {
		t.Fatalf("audit page %v %v", prior, err)
	}
	if _, err = db.db.Exec("DROP TABLE remote_audit"); err != nil {
		t.Fatal(err)
	}
	if c.SetReadGrant(ctx, "w", p, false) == nil {
		t.Fatal("reported grant change without audit")
	}
	visible, err := c.Visible(ctx, []domain.Principal{p})
	if err != nil || len(visible) != 1 {
		t.Fatalf("grant did not roll back: %v %v", visible, err)
	}
}

func TestOnlineGrantManagerCannotSelfElevate(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	c := appremote.NewCatalog(db, nil)
	p := domain.Principal{Kind: "user", ID: "operator"}
	if err := c.CreateHost(ctx, domain.Host{ID: "h", Address: "localhost:22"}); err != nil {
		t.Fatal(err)
	}
	if err := c.CreateWorkspace(ctx, domain.Workspace{ID: "w", HostID: "h", Root: "/docs"}); err != nil {
		t.Fatal(err)
	}
	if err := c.ManageReadGrant(ctx, p, "w", p, true); !errors.Is(err, port.ErrDenied) {
		t.Fatal(err)
	}
	if _, err := c.ManagedGrants(ctx, p); !errors.Is(err, port.ErrDenied) {
		t.Fatal(err)
	}
	if err := c.SetManager(ctx, p.ID, true); err != nil {
		t.Fatal(err)
	}
	if err := c.ManageReadGrant(ctx, p, "w", p, true); err != nil {
		t.Fatal(err)
	}
	groups, err := c.ManagedGrants(ctx, p)
	if err != nil || len(groups) != 1 || !slices.Equal(groups[0].Readers, []domain.Principal{p}) {
		t.Fatalf("manager inventory: %v %v", groups, err)
	}
	if err := c.ManageReadGrant(ctx, p, "w", p, false); err != nil {
		t.Fatal(err)
	}
	entries, err := c.AuditBefore(ctx, 0)
	if err != nil || entries[0].Actors[0] != p || entries[0].Action != event.ActionRemoteRevokeRead {
		t.Fatalf("manager audit: %v %v", entries, err)
	}
	if err := c.SetManager(ctx, p.ID, false); err != nil {
		t.Fatal(err)
	}
	if err := c.ManageReadGrant(ctx, p, "w", p, true); !errors.Is(err, port.ErrDenied) {
		t.Fatal(err)
	}
	if err := c.ManageReadGrant(ctx, domain.LocalAdmin(), "w", p, true); !errors.Is(err, port.ErrDenied) {
		t.Fatal(err)
	}
}

func TestReadKeyExpiry(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	digest := make([]byte, 32)
	p := domain.Principal{Kind: "client", ID: "reader"}
	if err := db.CreateReadKey(ctx, "one", p, digest, 123); err != nil {
		t.Fatal(err)
	}
	if got, err := db.ReadKeyPrincipal(ctx, digest, 122); err != nil || got != p {
		t.Fatal(err)
	}
	if _, err := db.ReadKeyPrincipal(ctx, digest, 123); !errors.Is(err, port.ErrDenied) {
		t.Fatal(err)
	}
}

func TestPersonalWorkspaceGrantIsAtomic(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	c := appremote.NewCatalog(db, nil)
	if err := c.CreateHost(ctx, domain.Host{ID: "h", Address: "localhost:22"}); err != nil {
		t.Fatal(err)
	}
	w := domain.Workspace{ID: "docs", HostID: "h", Root: "/docs"}
	user := domain.Principal{Kind: "user", ID: "owner"}
	if _, err := db.db.Exec(`CREATE TRIGGER fail_first_grant BEFORE INSERT ON remote_read_grants BEGIN SELECT RAISE(ABORT,'test rollback'); END`); err != nil {
		t.Fatal(err)
	}
	if err := c.CreatePersonalWorkspace(ctx, w, user); err == nil {
		t.Fatal("accepted failed grant")
	}
	if spaces, err := c.Inventory(ctx); err != nil || len(spaces) != 0 {
		t.Fatalf("incomplete workspace after rollback: %v %v", spaces, err)
	}
	if _, err := db.db.Exec("DROP TRIGGER fail_first_grant"); err != nil {
		t.Fatal(err)
	}
	if err := c.CreatePersonalWorkspace(ctx, w, user); err != nil {
		t.Fatal(err)
	}
	for _, other := range []domain.Principal{{Kind: "user", ID: "other"}, {Kind: "agent", ID: "owner"}, {Kind: "client", ID: "owner"}} {
		if spaces, err := c.Visible(ctx, []domain.Principal{other}); err != nil || len(spaces) != 0 {
			t.Fatalf("unexpected visibility %v %v", spaces, err)
		}
	}
	if err := c.SetReadGrant(ctx, w.ID, user, false); err != nil {
		t.Fatal(err)
	}
	if err := c.CreatePersonalWorkspace(ctx, w, user); err == nil {
		t.Fatal("duplicate creation succeeded")
	}
	if spaces, err := c.Visible(ctx, []domain.Principal{user}); err != nil || len(spaces) != 0 {
		t.Fatalf("revoked workspace visible: %v %v", spaces, err)
	}
}
