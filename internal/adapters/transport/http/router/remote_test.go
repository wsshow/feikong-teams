package router

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"fkteams/internal/adapters/storage/sqlite"
	"fkteams/internal/adapters/transport/http/handler"
	"fkteams/internal/app/config"
	"fkteams/internal/app/execution"
	appremote "fkteams/internal/app/remote"
	"fkteams/internal/domain/remote"
)

func TestReadKeysAreIsolatedAndCannotEnterOtherRoutes(t *testing.T) {
	t.Setenv("FEIKONG_APP_DIR", t.TempDir())
	previous := config.Get()
	defer func() {
		if err := config.Save(previous); err != nil {
			t.Error(err)
		}
	}()
	if err := config.Save(&config.Config{Server: config.Server{Auth: config.ServerAuth{Enabled: true, Username: "operator", Password: t.TempDir(), Secret: t.TempDir()}}}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	c := appremote.NewCatalog(db, nil)
	rt := handler.NewRuntime(handler.RuntimeOptions{Dependencies: execution.Dependencies{RemoteCatalog: c}})
	defer rt.Close()
	router, err := InitAPIWithRuntime(nil, rt)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.CreateHost(ctx, remote.Host{ID: "server", Address: "localhost:22"}); err != nil {
		t.Fatal(err)
	}
	keys := make(map[string]string)
	for _, user := range []string{"alice", "bob"} {
		p := remote.Principal{Kind: "user", ID: user}
		if err := c.CreateWorkspace(ctx, remote.Workspace{ID: user, Root: "/srv/" + user, HostID: "server"}); err != nil {
			t.Fatal(err)
		}
		if err := c.SetReadGrant(ctx, user, p, true); err != nil {
			t.Fatal(err)
		}
		key, err := c.IssueReadKey(ctx, user, p, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		keys[user] = key
	}
	request := func(method, path, key string, code int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, nil)
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != code {
			t.Fatalf("%s %s status %d want %d", method, path, rec.Code, code)
		}
		return rec
	}
	const list = "/api/fkteams/remote/workspaces"
	for user, key := range keys {
		rec := request("GET", list, key, 200)
		var body struct{ Data []remote.Workspace }
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || len(body.Data) != 1 || body.Data[0].ID != user {
			t.Fatalf("workspace isolation for %s", user)
		}
		request("PUT", list+"/alice/read-grants", key, 403)
		request("GET", "/api/fkteams/config", key, 403)
		request("POST", "/api/fkteams/stream/start", key, 403)
	}
	request("GET", list, "", http.StatusUnauthorized)
	if err := c.RevokeReadKey(ctx, "alice"); err != nil {
		t.Fatal(err)
	}
	request("GET", list, keys["alice"], 401)
	request("GET", list, keys["bob"], 200)
}
