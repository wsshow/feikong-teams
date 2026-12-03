package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"context"
	"fkteams/internal/app/config"
	appremote "fkteams/internal/app/remote"
	"fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
	"github.com/gin-gonic/gin"
)

type visibleCatalog struct {
	port.Catalog
	chain []remote.Principal
}

func (s *visibleCatalog) Workspaces(_ context.Context, p []remote.Principal) ([]remote.Workspace, error) {
	s.chain = p
	return []remote.Workspace{}, nil
}

func TestRemoteInventoryRequiresVerifiedPrincipal(t *testing.T) {
	store := &visibleCatalog{}
	rt := Runtime{}
	rt.RemoteCatalog = appremote.NewCatalog(store, nil)
	router := gin.New()
	router.GET("/inventory", rt.RemoteWorkspacesHandler())
	run := func(token string, want int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/inventory?user=other", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != want || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("response %d %s", rec.Code, rec.Body.String())
		}
		if want == 200 {
			var data struct{ Data []remote.Workspace }
			if err := json.Unmarshal(rec.Body.Bytes(), &data); err != nil || data.Data == nil {
				t.Fatal("expected JSON list")
			}
		}
	}
	previous := config.Get()
	saveHandlerConfig(t, config.Config{})
	defer func() {
		if err := config.Save(previous); err != nil {
			t.Error(err)
		}
	}()
	run("", 401)
	auth := config.ServerAuth{Enabled: true, Username: "operator", Password: t.TempDir(), Secret: t.TempDir()}
	saveHandlerConfig(t, config.Config{Server: config.Server{Auth: auth}})
	run("", 401)
	run(generateToken("other"), 401)
	if len(store.chain) > 0 {
		t.Fatal("queried unauthenticated catalog")
	}
	run(generateToken(auth.Username), 200)
	if len(store.chain) != 1 || store.chain[0] != (remote.Principal{Kind: "user", ID: "operator"}) {
		t.Fatalf("incorrect principal %v", store.chain)
	}
}
