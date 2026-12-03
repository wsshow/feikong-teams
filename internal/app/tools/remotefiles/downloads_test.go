package remotefiles

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"fkteams/internal/ports/storage"
)

type checkpointStore struct {
	storage.Documents
	data []byte
}

func (s *checkpointStore) Write(_ string, data []byte) error { s.data = data; return nil }
func (s *checkpointStore) Read(_ string) ([]byte, error)     { return s.data, nil }

func TestRecoverPublishedDownload(t *testing.T) {
	docs := &checkpointStore{}
	s := NewTransfers(docs, t.TempDir())
	folder := s.folder("owner")
	local := t.TempDir()
	r := &downloadRecord{downloadProgress: downloadProgress{ID: rand.Text(), Workspace: "w", Local: "result", State: "publishing"}, LocalRoot: local, PublishTemp: ".fkteams-" + rand.Text()}
	tmp := filepath.Join(local, r.PublishTemp)
	if err := os.WriteFile(tmp, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(tmp, filepath.Join(local, r.Local)); err != nil {
		t.Fatal(err)
	}
	staging, err := s.stageRoot(folder, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	staging.Close()
	if err := s.save(folder, r); err != nil {
		t.Fatal(err)
	}
	restarted := NewTransfers(docs, s.dir)
	pending, err := restarted.load(folder, r.ID)
	if err != nil {
		t.Fatal(err)
	}
	got, more := restarted.step(context.Background(), nil, "", folder, "remote_transfer_resume", pending, true)
	if more || got.ErrorMessage != "" || got.State != "completed" {
		t.Fatal(got)
	}
	for _, cleaned := range []string{tmp, filepath.Join(folder, r.ID)} {
		if _, err := os.Stat(cleaned); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("staging remains", cleaned, err)
		}
	}
	if _, err := os.Stat(filepath.Join(local, r.Local)); err != nil {
		t.Fatal(err)
	}
}

func TestDownloadRejectsLinkedStaging(t *testing.T) {
	s := NewTransfers(nil, t.TempDir())
	folder := s.folder("owner")
	outside := t.TempDir()
	if err := os.Symlink(outside, folder); err != nil {
		t.Skip(err)
	}
	if stage, err := s.stageRoot(folder, rand.Text()); err == nil {
		stage.Close()
		t.Fatal("accepted linked owner directory")
	}
	if files, err := os.ReadDir(outside); err != nil || len(files) != 0 {
		t.Fatal("wrote outside staging")
	}
}
