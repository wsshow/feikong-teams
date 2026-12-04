package sqlite

import (
	"bytes"
	"context"
	"crypto/rand"
	"fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
	"os"
	"path/filepath"
	"testing"
)

func TestSavedBrowserPasswordRestartAndBinding(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.db")
	actor := func(user string) context.Context {
		return port.WithAdminAuditActor(context.Background(), remote.Principal{Kind: "user", ID: user})
	}
	ctx := actor("owner")
	host := remote.Host{ID: "one", Address: "localhost:22"}
	db, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if err = db.CreateHost(ctx, host); err != nil {
		t.Fatal(err)
	}
	password := []byte(rand.Text())
	if err = db.SaveBrowserPassword(ctx, host, "reader", "fixture-pin", password); err != nil {
		t.Fatal(err)
	}
	var sealed []byte
	if err = db.db.QueryRow("SELECT sealed FROM remote_saved_logins").Scan(&sealed); err != nil || bytes.Contains(sealed, password) {
		t.Fatal("database did not store encrypted login")
	}
	if err = db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	user, pin, plain, err := db.BrowserPassword(ctx, host)
	if err != nil || user != "reader" || pin != "fixture-pin" || !bytes.Equal(plain, password) {
		t.Fatal("reopened login failed")
	}
	if _, _, _, err := db.BrowserPassword(actor("other"), host); err == nil {
		t.Fatal("another account obtained a login")
	}
	if _, err = db.db.Exec("UPDATE remote_saved_logins SET username='changed'"); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err = db.BrowserPassword(ctx, host); err == nil {
		t.Fatal("modified login decrypted")
	}
	if err = db.UpdateHostAddress(ctx, host.ID, host.Address, "localhost:23"); err != nil {
		t.Fatal(err)
	}
	host.Address = "localhost:23"
	if _, _, _, err = db.BrowserPassword(ctx, host); !os.IsNotExist(err) {
		t.Fatal("changed host retained password")
	}
}
