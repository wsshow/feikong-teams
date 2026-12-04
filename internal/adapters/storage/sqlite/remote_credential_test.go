package sqlite

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	appremote "fkteams/internal/app/remote"
	domain "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
)

func TestSharedSigningIdentityRotationAndRevocation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	dbPath := filepath.Join(t.TempDir(), "db")
	db, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	reader := delayedReader{started: make(chan string, 2)}
	c := appremote.NewCatalog(db, reader)
	first := "SHA256:" + base64.RawStdEncoding.EncodeToString(make([]byte, 32))
	second := "SHA256:" + base64.RawStdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	user := domain.Principal{Kind: "user", ID: "reader"}
	chain := []domain.Principal{user}
	check(c.CreateAgentCredential(ctx, "shared", first))
	profile := domain.ReadProfile{Username: "reader", HostKey: first, CredentialID: "shared"}
	hosts := []string{"east", "west"}
	for _, id := range hosts {
		check(c.CreateHost(ctx, domain.Host{ID: id, Address: "localhost:22"}))
		check(c.CreateWorkspace(ctx, domain.Workspace{ID: id, HostID: id, Root: "/docs"}))
		check(c.SetReadProfile(ctx, id, profile))
		check(c.SetReadGrant(ctx, id, user, true))
	}
	if err := c.CreateAgentCredential(ctx, "shared", second); err == nil {
		t.Fatal("overwrote credential")
	}
	for _, bad := range []domain.ReadProfile{
		{Username: "reader", HostKey: first, Identity: second, CredentialID: "shared"},
		{Username: "reader", HostKey: first, CredentialID: "missing"},
	} {
		if err := c.SetReadProfile(ctx, "east", bad); err == nil {
			t.Fatal("invalid binding accepted")
		}
	}
	for _, rotate := range []bool{true, false} {
		done := make(chan error, 2)
		for _, id := range hosts {
			go func() {
				data, err := c.ReadFile(ctx, chain, id, "one")
				if len(data) > 0 {
					err = errors.New("stale bytes released")
				}
				done <- err
			}()
		}
		for range hosts {
			select {
			case <-reader.started:
			case <-ctx.Done():
				t.Fatal("read never started")
			}
		}
		if rotate {
			check(c.RotateAgentCredential(ctx, "shared", second, 1))
			if err := c.RevokeAgentCredential(ctx, "shared", 1); err == nil {
				t.Fatal("stale mutation succeeded")
			}
			for _, id := range hosts {
				target, err := db.ReadTarget(ctx, id, chain)
				check(err)
				if target.Profile.Identity != second || target.Profile.HostKey != first {
					t.Fatal("rotation did not preserve host trust")
				}
			}
		} else {
			check(c.RevokeAgentCredential(ctx, "shared", 2))
		}
		for range hosts {
			select {
			case err := <-done:
				if !errors.Is(err, port.ErrDenied) {
					t.Fatalf("old read returned %v", err)
				}
			case <-ctx.Done():
				t.Fatal("read survived credential change")
			}
		}
	}
	check(db.Close())
	db, err = Open(ctx, dbPath)
	check(err)
	c = appremote.NewCatalog(db, nil)
	for _, id := range hosts {
		if _, err := db.ReadTarget(ctx, id, chain); !errors.Is(err, port.ErrDenied) {
			t.Fatal("revocation lost after restart")
		}
	}
	if c.CreateAgentCredential(ctx, "shared", first) == nil || c.SetReadProfile(ctx, "east", profile) == nil || c.RotateAgentCredential(ctx, "shared", first, 3) == nil {
		t.Fatal("revoked identity revived")
	}
	inventory, err := c.OwnerInventory(ctx)
	check(err)
	if len(inventory.Credentials) != 1 || !inventory.Credentials[0].Revoked || inventory.Credentials[0].Version != 3 {
		t.Fatal("invalid credential inventory")
	}
}

func TestUpgradeV6KeepsExistingDirectProfile(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "db")
	db, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.db.Exec(`ALTER TABLE remote_read_profiles DROP COLUMN credential_id;
 DROP TRIGGER forget_login_on_address; DROP TABLE remote_host_trust; DROP TABLE remote_saved_logins; DROP TABLE remote_build_jobs; DROP TRIGGER job_created; DROP TRIGGER job_transition; DROP TABLE remote_job_history; DROP TABLE remote_job_policy; DROP TRIGGER remote_job_finished; DROP TABLE remote_job_events; DROP TABLE remote_job_deps; DROP TABLE remote_jobs; DROP TABLE remote_batches; DROP TABLE remote_edit_grants; DROP TABLE remote_route_members; DROP TABLE remote_routes; DROP TABLE remote_probe_vault; DROP TABLE remote_agent_credentials; PRAGMA user_version=6;
 INSERT INTO remote_hosts VALUES ('legacy','localhost:22');
 INSERT INTO remote_workspaces VALUES ('docs','legacy','/docs');
 INSERT INTO remote_read_grants VALUES('docs','user','operator');
 INSERT INTO remote_read_profiles VALUES ('legacy','reader','old-host','old-identity');`)
	if err != nil {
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
	target, err := db.ReadTarget(ctx, "docs", []domain.Principal{{Kind: "user", ID: "operator"}})
	if err != nil || target.Profile.Identity != "old-identity" || target.Profile.CredentialID != "" {
		t.Fatal("upgrade changed legacy identity")
	}
}

func TestRouteReviewChecksStoredFactsWithoutDialing(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	c := appremote.NewCatalog(db, nil)
	fp := "SHA256:" + base64.RawStdEncoding.EncodeToString(make([]byte, 32))
	if err := c.CreateAgentCredential(ctx, "shared", fp); err != nil {
		t.Fatal(err)
	}
	for _, h := range []domain.Host{{ID: "jump", Address: "BASTION.example:22"}, {ID: "alias", Address: "bastion.example.:22"}, {ID: "target", Address: "target.example:22"}, {ID: "empty", Address: "empty.example:22"}} {
		if err := c.CreateHost(ctx, h); err != nil {
			t.Fatal(err)
		}
		if h.ID != "empty" {
			if err := c.SetReadProfile(ctx, h.ID, domain.ReadProfile{Username: "reader", HostKey: fp, CredentialID: "shared"}); err != nil {
				t.Fatal(err)
			}
		}
	}
	review, err := c.ReviewRoute(ctx, []string{"jump", "target"}, 1)
	if err != nil || !review.Valid || len(review.Steps) != 2 || review.Steps[0].ID != "jump" {
		t.Fatal("valid configuration rejected")
	}
	review, err = c.ReviewRoute(ctx, []string{"jump", "alias", "missing", "empty", "target"}, 2)
	if err != nil || review.Valid || !review.OverLimit || len(review.Steps) != 5 || !slices.Contains(review.Steps[1].Issues, "repeated_node") || !slices.Contains(review.Steps[2].Issues, "unknown_host") || len(review.Steps[3].Issues) != 2 {
		t.Fatal("incomplete route diagnostics")
	}
	if err := c.RevokeAgentCredential(ctx, "shared", 1); err != nil {
		t.Fatal(err)
	}
	review, err = c.ReviewRoute(ctx, []string{"target"}, 0)
	if err != nil || review.Valid || !slices.Contains(review.Steps[0].Issues, "revoked_credential") {
		t.Fatal("revoked identity accepted")
	}
	for _, ids := range [][]string{nil, {"../target"}, make([]string, 34)} {
		if _, err := c.ReviewRoute(ctx, ids, 3); !errors.Is(err, appremote.ErrRouteInput) {
			t.Fatal("invalid input accepted")
		}
	}
}

type delayedInspection struct {
	delayedReader
	startedInspection chan struct{}
	complete          chan struct{}
}

func (i *delayedInspection) InspectSigner(ctx context.Context, _ string) (domain.SignerStatus, error) {
	close(i.startedInspection)
	select {
	case <-ctx.Done():
		return domain.SignerStatus{}, ctx.Err()
	case <-i.complete:
		return domain.SignerStatus{Loaded: true}, nil
	}
}

func TestRotationDiscardsStaleSignerStatus(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	inspector := &delayedInspection{startedInspection: make(chan struct{}), complete: make(chan struct{})}
	c := appremote.NewCatalog(db, inspector)
	fp := "SHA256:" + base64.RawStdEncoding.EncodeToString(make([]byte, 32))
	if err := c.CreateAgentCredential(ctx, "signer", fp); err != nil {
		t.Fatal(err)
	}
	checked := make(chan error, 1)
	go func() {
		s, err := c.InspectAgentCredential(ctx, "signer")
		if s.Loaded {
			err = errors.New("returned stale signer status")
		}
		checked <- err
	}()
	select {
	case <-inspector.startedInspection:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := c.RotateAgentCredential(ctx, "signer", fp, 1); err != nil {
		t.Fatal(err)
	}
	close(inspector.complete)
	select {
	case err := <-checked:
		if !errors.Is(err, port.ErrDenied) {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

type blockedProbe struct{ entered chan struct{} }

func (*blockedProbe) ValidateLogin(port.ProbeLogin) bool { return true }
func (p *blockedProbe) Check(ctx context.Context, _ []domain.RouteNodeFacts, _ int, _ map[string]port.ProbeLogin) domain.ProbeResult {
	close(p.entered)
	<-ctx.Done()
	return domain.ProbeResult{}
}

func TestVaultRotationCancelsProbeAndDetectsTampering(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	c := appremote.NewCatalog(db, nil)
	checker := &blockedProbe{entered: make(chan struct{})}
	probe := appremote.NewManualProbe(c, checker, db)
	key := make([]byte, 32)
	rand.Read(key)
	profile := domain.VaultProfile{HostID: "node", Username: "reader", HostKey: "SHA256:" + base64.RawStdEncoding.EncodeToString(key), Kind: "password"}
	if err := c.CreateHost(ctx, domain.Host{ID: "node", Address: "localhost:22"}); err != nil {
		t.Fatal(err)
	}
	login := port.ProbeLogin{Kind: "password", Secret: []byte(rand.Text())}
	if err := probe.SaveLogin(ctx, profile, login, make([]byte, 32)); !errors.Is(err, appremote.ErrVaultKey) {
		t.Fatal("cleared key accepted on initial save")
	}
	if err := probe.SaveLogin(ctx, profile, login, key); err != nil {
		t.Fatal(err)
	}
	cancelCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	outcome := make(chan error, 1)
	go func() { _, err := probe.Verify(cancelCtx, nil, []string{"node"}, 0, key); outcome <- err }()
	select {
	case <-checker.entered:
	case <-cancelCtx.Done():
		t.Fatal("probe did not start")
	}
	if _, err := probe.Verify(ctx, nil, []string{"node"}, 0, key); !errors.Is(err, appremote.ErrReadCapacity) {
		t.Fatal("concurrent batch not refused")
	}
	if err := probe.SaveLogin(ctx, profile, login, key); err == nil {
		t.Fatal("blind overwrite succeeded")
	}
	snapshot, err := c.OwnerInventory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	profile.Revision = snapshot.VaultProfiles[0].Revision
	wrongKey := make([]byte, 32)
	rand.Read(wrongKey)
	if probe.SaveLogin(ctx, profile, login, wrongKey) == nil {
		t.Fatal("rotated with a different vault key")
	}
	if err := probe.SaveLogin(ctx, profile, login, key); err != nil {
		t.Fatal(err)
	}
	if err := <-outcome; !errors.Is(err, port.ErrDenied) {
		t.Fatal("rotation did not invalidate the batch")
	}
	if _, err := db.db.Exec("UPDATE remote_probe_vault SET username='changed'"); err != nil {
		t.Fatal(err)
	}
	if _, err := probe.Verify(ctx, nil, []string{"node"}, 0, key); !errors.Is(err, appremote.ErrVaultKey) {
		t.Fatal("metadata substitution succeeded")
	}
}
