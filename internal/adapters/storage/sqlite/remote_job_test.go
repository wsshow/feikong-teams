package sqlite

import (
	"context"
	"encoding/base64"
	"errors"
	app "fkteams/internal/app/remote"
	d "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
	"path/filepath"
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
