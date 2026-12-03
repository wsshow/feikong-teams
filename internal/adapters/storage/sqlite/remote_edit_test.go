package sqlite

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"path/filepath"
	"testing"
	"time"

	app "fkteams/internal/app/remote"
	"fkteams/internal/app/workspace"
	"fkteams/internal/domain/event"
	d "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
)

type stagedEditor struct {
	started   chan struct{}
	resume    chan struct{}
	published bool
}

func (*stagedEditor) ReadFile(context.Context, d.ReadTarget, string) ([]byte, error) {
	return nil, io.ErrUnexpectedEOF
}
func (e *stagedEditor) ReplaceText(_ context.Context, _ d.ReadTarget, _ string, _ string, _ []byte, authorize func(func() error) error) error {
	close(e.started)
	<-e.resume
	return authorize(func() error { e.published = true; return io.ErrUnexpectedEOF })
}
func TestEditRevocationAndLostPublishReply(t *testing.T) {
	for _, revoke := range []bool{true, false} {
		ctx := context.Background()
		db, err := Open(ctx, filepath.Join(t.TempDir(), "db"))
		if err != nil {
			t.Fatal(err)
		}
		writer := &stagedEditor{started: make(chan struct{}), resume: make(chan struct{})}
		c := app.NewCatalog(db, writer)
		user := d.Principal{Kind: "user", ID: "u"}
		fp := "SHA256:" + base64.RawStdEncoding.EncodeToString(make([]byte, 32))
		for _, err := range []error{c.CreateHost(ctx, d.Host{ID: "h", Address: "localhost:22"}), c.CreateWorkspace(ctx, d.Workspace{ID: "w", HostID: "h", Root: "/w"}), c.SetReadProfile(ctx, "h", d.ReadProfile{Username: "user", HostKey: fp, Identity: fp}), c.SetReadGrant(ctx, "w", user, true), c.SetEditGrant(ctx, "w", user.ID, true)} {
			if err != nil {
				t.Fatal(err)
			}
		}
		done := make(chan error, 1)
		go func() {
			done <- c.SaveBrowserText(ctx, user, "w", "note", workspace.TextVersion(nil), "draft", func() bool { return true })
		}()
		select {
		case <-writer.started:
		case <-time.After(3 * time.Second):
			t.Fatal("did not prepare write")
		}
		if revoke {
			if err := c.SetEditGrant(ctx, "w", user.ID, false); err != nil {
				t.Fatal(err)
			}
		}
		close(writer.resume)
		err = <-done
		if revoke {
			if writer.published || !errors.Is(err, port.ErrDenied) {
				t.Fatal("published after revoke", err)
			}
		} else {
			if !writer.published || !errors.Is(err, app.ErrPublishUnconfirmed) {
				t.Fatal("lost ack treated as final", err)
			}
			audit, err := c.AuditBefore(ctx, 0)
			if err != nil || audit[0].Action != event.ActionRemoteSaveText || audit[0].Outcome != "unconfirmed" {
				t.Fatal("missing uncertain audit", audit, err)
			}
			jobs := app.NewJobs(c, db)
			if err := jobs.Start(ctx); err != nil {
				t.Fatal(err)
			}
			j, err := jobs.Submit(ctx, user, "read", d.CheckSpec{Workspace: "w", Path: "note", Version: workspace.TextVersion(nil), Timeout: 3})
			if err != nil {
				t.Fatal(err)
			}
			end := time.Now().Add(3 * time.Second)
			for {
				rows, err := jobs.List(ctx, user)
				if err != nil {
					t.Fatal(err)
				}
				if len(rows) == 1 && rows[0].ID == j.ID && rows[0].State == d.Unconfirmed {
					break
				}
				if time.Now().After(end) {
					t.Fatal("lost read reply treated as success", rows)
				}
				time.Sleep(10 * time.Millisecond)
			}
			if err := jobs.Stop(ctx); err != nil {
				t.Fatal(err)
			}
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
