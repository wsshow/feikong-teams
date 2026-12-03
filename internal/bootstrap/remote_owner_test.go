package bootstrap

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestRemoteOwnerRotationAndFileBoundary(t *testing.T) {
	dir := t.TempDir()
	data := filepath.Join(dir, "data")
	if err := os.Mkdir(data, 0700); err != nil {
		t.Fatal(err)
	}
	name := filepath.Join(data, "remote-owner.key")
	first, err := rotateRemoteOwner(dir)
	if err != nil {
		t.Fatal(err)
	}
	token, err := os.ReadFile(name)
	if err != nil || sha256.Sum256(token) != first {
		t.Fatal("invalid owner file")
	}
	info, err := os.Stat(name)
	if err != nil || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		t.Fatal("owner file must be private")
	}
	next, err := rotateRemoteOwner(dir)
	if err != nil || first == next {
		t.Fatal("failed to rotate owner proof")
	}
	if runtime.GOOS == "windows" {
		return
	}
	outside := t.TempDir()
	path := filepath.Join(outside, "other")
	if err := os.Remove(name); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path, name); err != nil {
		t.Fatal(err)
	}
	if _, err := rotateRemoteOwner(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("followed owner symlink")
	}
	alias := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(alias, "data")); err != nil {
		t.Fatal(err)
	}
	if _, err := rotateRemoteOwner(alias); err == nil {
		t.Fatal("accepted symlinked data directory")
	}
}
