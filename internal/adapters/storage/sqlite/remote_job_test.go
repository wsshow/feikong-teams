package sqlite

import (
	"context"
	"encoding/base64"
	"errors"
	app "fkteams/internal/app/remote"
	d "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestJobRestartAndOwnerIsolation(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "jobs.db")
	db, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	j, err := db.AddJob(ctx, "first", "key", "digest", d.CheckSpec{Workspace: "docs"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.CancelJob(ctx, "other", j.ID); !errors.Is(err, port.ErrDenied) {
		t.Fatal(err)
	}
	if rows, err := db.Jobs(ctx, "other"); err != nil || len(rows) != 0 {
		t.Fatal(rows, err)
	}
	for _, scope := range []struct {
		owner, workspace string
		allowed          bool
	}{{"first", "docs", true}, {"other", "docs", false}, {"first", "other-workspace", false}} {
		rows, err := db.WorkspaceJobs(ctx, scope.owner, scope.workspace)
		if err != nil || (len(rows) == 1) != scope.allowed {
			t.Fatal(scope, rows, err)
		}
		entry, err := db.WorkspaceJob(ctx, scope.owner, scope.workspace, j.ID)
		if (err == nil) != scope.allowed || scope.allowed && entry.ID != j.ID {
			t.Fatal(scope, entry, err)
		}
	}
	if next, err := db.NextJob(ctx); err != nil || next.State != d.Running {
		t.Fatal(next, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.InterruptJobs(ctx); err != nil {
		t.Fatal(err)
	}
	got, err := db.Jobs(ctx, "first")
	if err != nil || got[0].State != d.Interrupted {
		t.Fatal(got, err)
	}
	if next, err := db.NextJob(ctx); err != nil || next.ID != "" {
		t.Fatal("unexpected redispatch", next, err)
	}
	second, err := db.AddJob(ctx, "first", "other", "digest", d.CheckSpec{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.NextJob(ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.CancelJob(ctx, "first", second.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.EndJob(ctx, second.ID, d.Succeeded); err != nil {
		t.Fatal(err)
	}
	got, err = db.Jobs(ctx, "first")
	if err != nil || got[0].State != d.Cancelled {
		t.Fatal(got, err)
	}
}

func TestJobWaitCancellationAndTimeout(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "jobs.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	reader := delayedReader{started: make(chan string, 1)}
	catalog := app.NewCatalog(db, reader)
	user := d.Principal{Kind: "user", ID: "operator"}
	fp := "SHA256:" + base64.RawStdEncoding.EncodeToString(make([]byte, 32))
	for _, err := range []error{catalog.CreateHost(ctx, d.Host{ID: "end", Address: "localhost:22"}), catalog.CreateWorkspace(ctx, d.Workspace{ID: "docs", HostID: "end", Root: "/docs"}), catalog.SetReadProfile(ctx, "end", d.ReadProfile{Username: "reader", Identity: fp, HostKey: fp}), catalog.SetReadGrant(ctx, "docs", user, true)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	jobs := app.NewJobs(catalog, db)
	if err := jobs.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer jobs.Stop(ctx)
	for _, want := range []d.JobState{d.Cancelled, d.TimedOut} {
		spec := d.CheckSpec{Workspace: "docs", Path: "note", Version: strings.Repeat("0", 64), Timeout: 1}
		j, err := jobs.Submit(ctx, user, string(want), spec)
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-reader.started:
		case <-time.After(3 * time.Second):
			t.Fatal("never dispatched")
		}
		if want == d.Cancelled {
			if err := jobs.Cancel(ctx, user, j.ID); err != nil {
				t.Fatal(err)
			}
		}
		end := time.Now().Add(4 * time.Second)
		for {
			rows, err := jobs.List(ctx, user)
			if err != nil {
				t.Fatal(err)
			}
			if rows[0].State == want {
				break
			}
			if time.Now().After(end) {
				t.Fatalf("state %s want %s", rows[0].State, want)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}

func TestBatchTwoRootsJoinAndFailurePolicy(t *testing.T) {
	for _, stop := range []bool{false, true} {
		ctx := context.Background()
		db, err := Open(ctx, filepath.Join(t.TempDir(), "docs.db"))
		if err != nil {
			t.Fatal(err)
		}
		b := d.BatchSpec{StopOnFailure: stop}
		for i, after := range [][]int{nil, nil, {0, 1}, {2}, nil} {
			b.Steps = append(b.Steps, d.BatchStep{CheckSpec: d.CheckSpec{Path: strconv.Itoa(i)}, After: after})
		}
		id, err := db.AddBatch(ctx, "first", "daily", "digest", b)
		if err != nil {
			t.Fatal(err)
		}
		if again, err := db.AddBatch(ctx, "first", "daily", "digest", b); err != nil || again != id {
			t.Fatal("batch replay", again, err)
		}
		if _, err := db.AddBatch(ctx, "first", "daily", "different", b); !errors.Is(err, port.ErrJobConflict) {
			t.Fatal(err)
		}
		first, err := db.NextJob(ctx)
		if err != nil || first.Path != "0" {
			t.Fatal(first, err)
		}
		second, err := db.NextJob(ctx)
		if err != nil || second.Path != "1" {
			t.Fatal(second, err)
		}
		if err := db.EndJob(ctx, first.ID, d.Changed); err != nil {
			t.Fatal(err)
		}
		next, err := db.NextJob(ctx)
		if err != nil || (stop && next.ID != "") || (!stop && next.Path != "4") {
			t.Fatal("failure policy", next, err)
		}
		if err := db.EndJob(ctx, second.ID, d.Succeeded); err != nil {
			t.Fatal(err)
		}
		rows, err := db.Jobs(ctx, "first")
		if err != nil || len(rows) != 5 {
			t.Fatal(rows, err)
		}
		for _, r := range rows {
			if r.Batch != id || ((r.Path == "2" || r.Path == "3") && r.State != d.Skipped) {
				t.Fatal(r)
			}
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestBatchDependencyStartsAfterBothSucceed(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	b := d.BatchSpec{Steps: []d.BatchStep{{}, {}, {After: []int{0, 1}}}}
	if _, err := db.AddBatch(ctx, "owner", "batch", "digest", b); err != nil {
		t.Fatal(err)
	}
	a, err := db.NextJob(ctx)
	if err != nil {
		t.Fatal(err)
	}
	c, err := db.NextJob(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.EndJob(ctx, a.ID, d.Succeeded); err != nil {
		t.Fatal(err)
	}
	if j, err := db.NextJob(ctx); err != nil || j.ID != "" {
		t.Fatal("join ran early", j, err)
	}
	if err := db.EndJob(ctx, c.ID, d.Succeeded); err != nil {
		t.Fatal(err)
	}
	if j, err := db.NextJob(ctx); err != nil || j.ID == "" {
		t.Fatal("join never ran", j, err)
	}
}

func TestCompletionAtomicityRedeliveryAndAck(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "queue.db")
	db, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	j, err := db.AddJob(ctx, "a", "key", "digest", d.CheckSpec{Workspace: "docs", Path: "note"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.NextJob(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.db.Exec("CREATE TRIGGER fail_outbox BEFORE INSERT ON remote_job_events BEGIN SELECT RAISE(ABORT,'injected'); END"); err != nil {
		t.Fatal(err)
	}
	if err := db.EndJob(ctx, j.ID, d.Succeeded); err == nil {
		t.Fatal("notification failure accepted")
	}
	rows, err := db.Jobs(ctx, "a")
	if err != nil || rows[0].State != d.Running {
		t.Fatal("terminal without event", rows, err)
	}
	if _, err := db.db.Exec("DROP TRIGGER fail_outbox"); err != nil {
		t.Fatal(err)
	}
	if err := db.EndJob(ctx, j.ID, d.Succeeded); err != nil {
		t.Fatal(err)
	}
	first, err := db.JobEvents(ctx, "a")
	if err != nil || len(first) != 1 {
		t.Fatal(first, err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	retry, err := db.JobEvents(ctx, "a")
	if err != nil || len(retry) != 1 || retry[0] != first[0] {
		t.Fatal("redelivery changed", retry, err)
	}
	if got, err := db.JobEvents(ctx, "b"); err != nil || len(got) != 0 {
		t.Fatal("cross-owner delivery", got, err)
	}
	if err := db.AckJobEvent(ctx, "b", j.ID); !errors.Is(err, port.ErrDenied) {
		t.Fatal(err)
	}
	for range 2 {
		if err := db.AckJobEvent(ctx, "a", j.ID); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := db.JobEvents(ctx, "a"); err != nil || len(got) != 0 {
		t.Fatal("acknowledged event redelivered", got, err)
	}
}

func TestJobPolicyAdmissionAndInFlightLimits(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	p := d.JobPolicy{Parallel: 1, Quota: 2, Revision: 1}
	if err := db.SetJobPolicy(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := db.SetJobPolicy(ctx, p); !errors.Is(err, port.ErrJobConflict) {
		t.Fatal("stale policy", err)
	}
	for _, key := range []string{"a", "b"} {
		if _, err := db.AddJob(ctx, "first", key, key, d.CheckSpec{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.AddJob(ctx, "first", "c", "c", d.CheckSpec{}); !errors.Is(err, port.ErrJobCapacity) {
		t.Fatal(err)
	}
	if _, err := db.AddBatch(ctx, "other", "batch", "digest", d.BatchSpec{Steps: make([]d.BatchStep, 3)}); !errors.Is(err, port.ErrJobCapacity) {
		t.Fatal(err)
	}
	first, err := db.NextJob(ctx)
	if err != nil || first.ID == "" {
		t.Fatal(first, err)
	}
	if j, err := db.NextJob(ctx); err != nil || j.ID != "" {
		t.Fatal("parallel limit exceeded", j, err)
	}
	p.Parallel = 2
	p.Revision = 2
	if err := db.SetJobPolicy(ctx, p); err != nil {
		t.Fatal(err)
	}
	if j, err := db.NextJob(ctx); err != nil || j.ID == "" {
		t.Fatal("capacity increase ignored", j, err)
	}
	if err := db.SetJobPolicy(ctx, d.JobPolicy{Parallel: 1, Quota: 1, Revision: 3}); err != nil {
		t.Fatal(err)
	}
	rows, err := db.Jobs(ctx, "first")
	if err != nil || rows[0].State != d.Running || rows[1].State != d.Running {
		t.Fatal("changed running jobs", rows, err)
	}
}

func TestJobHistoryCursorAndOwner(t *testing.T) {
	ctx := context.Background()
	db, err := Open(ctx, filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	j, err := db.AddJob(ctx, "owner", "k", "digest", d.CheckSpec{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.NextJob(ctx); err != nil {
		t.Fatal(err)
	}
	if err := db.CancelJob(ctx, "owner", j.ID); err != nil {
		t.Fatal(err)
	}
	if err := db.EndJob(ctx, j.ID, d.Unconfirmed); err != nil {
		t.Fatal(err)
	}
	rows, err := db.JobHistory(ctx, "owner", j.ID, 0)
	if err != nil || len(rows) != 4 {
		t.Fatal(rows, err)
	}
	for i, want := range []d.JobState{d.Queued, d.Running, d.Cancelling, d.Cancelled} {
		if rows[i].State != want || rows[i].Snapshot {
			t.Fatal(rows[i])
		}
	}
	last, err := db.JobHistory(ctx, "owner", j.ID, rows[2].Sequence)
	if err != nil || len(last) != 1 || last[0] != rows[3] {
		t.Fatal(last, err)
	}
	if _, err := db.JobHistory(ctx, "other", j.ID, 0); !errors.Is(err, port.ErrDenied) {
		t.Fatal(err)
	}
}

func TestBuildJobReopenKeepsRequestBoundToOriginalIdentity(t *testing.T) {
	ctx := context.Background()
	name := filepath.Join(t.TempDir(), "builds.db")
	db, err := Open(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if db != nil {
			db.Close()
		}
	}()
	c := app.NewCatalog(db, nil)
	if err := c.CreateHost(ctx, d.Host{ID: "build", Address: "localhost:22"}); err != nil {
		t.Fatal(err)
	}
	if err := c.CreateWorkspace(ctx, d.Workspace{ID: "repo", HostID: "build", Root: "/srv/repo"}); err != nil {
		t.Fatal(err)
	}
	job := d.BuildJob{ID: "sample", Workspace: "repo", Profile: "release", Created: 15, Dispatch: "unconfirmed"}
	if err := db.ReserveBuild(ctx, "owner", "key", "identity", job); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(ctx, name)
	if err != nil {
		t.Fatal(err)
	}
	c = app.NewCatalog(db, nil)
	got, pin, err := db.BuildByKey(ctx, "owner", "repo", "key")
	if err != nil || got != job || pin != "identity" {
		t.Fatal(got, pin, err)
	}
	if err := db.ReserveBuild(ctx, "owner", "key", "identity", job); err == nil {
		t.Fatal("duplicated durable intent")
	}
	for _, denied := range []struct{ owner, pin string }{{"other", "identity"}, {"owner", "other"}} {
		if _, err := db.BuildByID(ctx, denied.owner, "repo", denied.pin, job.ID); err == nil {
			t.Fatal("read foreign job")
		}
		if rows, err := db.BuildList(ctx, denied.owner, "repo", denied.pin); err != nil || len(rows) != 0 {
			t.Fatal(rows, err)
		}
	}
	if err := c.DeleteWorkspace(ctx, "repo"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.BuildByID(ctx, "owner", "repo", "identity", job.ID); err == nil {
		t.Fatal("retained removed workspace binding")
	}
}
