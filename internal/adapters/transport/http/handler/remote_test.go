package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"context"
	"fkteams/internal/app/config"
	"fkteams/internal/app/execution"
	appremote "fkteams/internal/app/remote"
	"fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
	"github.com/gin-gonic/gin"
	"time"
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
	run := func(token string, want int) string {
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
		return rec.Body.String()
	}
	previous := config.Get()
	saveHandlerConfig(t, config.Config{})
	defer func() {
		if err := config.Save(previous); err != nil {
			t.Error(err)
		}
	}()
	if body := run("", 401); !strings.Contains(body, "配置 → 服务 → Web 认证") {
		t.Fatalf("missing Web authentication setup instructions: %s", body)
	}
	auth := config.ServerAuth{Enabled: true, Username: "operator", Password: t.TempDir(), Secret: t.TempDir()}
	saveHandlerConfig(t, config.Config{Server: config.Server{Auth: auth}})
	if body := run("", 401); !strings.Contains(body, "请先登录非空小队") {
		t.Fatalf("missing Web sign-in instructions: %s", body)
	}
	run(generateToken("other"), 401)
	if len(store.chain) > 0 {
		t.Fatal("queried unauthenticated catalog")
	}
	run(generateToken(auth.Username), 200)
	if len(store.chain) != 1 || store.chain[0] != (remote.Principal{Kind: "user", ID: "operator"}) {
		t.Fatalf("incorrect principal %v", store.chain)
	}
}

type drainReadStore struct {
	port.Catalog
	audited chan struct{}
}

func (s drainReadStore) ReadTarget(context.Context, string, []remote.Principal) (remote.ReadTarget, error) {
	return remote.ReadTarget{Workspace: remote.Workspace{ID: "docs", HostID: "dev", Root: "/docs"}}, nil
}
func (s drainReadStore) RecordAudit(context.Context, remote.AuditEntry) error {
	close(s.audited)
	return nil
}

type drainingRead struct{ started, cancelled, release chan struct{} }

func (r drainingRead) ReadFile(ctx context.Context, _ remote.ReadTarget, _ string) ([]byte, error) {
	close(r.started)
	<-ctx.Done()
	close(r.cancelled)
	<-r.release
	return nil, ctx.Err()
}
func TestRemoteReadDrainsBeforeRuntimeShutdown(t *testing.T) {
	previous := config.Get()
	auth := config.ServerAuth{Enabled: true, Username: "reader", Password: t.TempDir(), Secret: t.TempDir()}
	saveHandlerConfig(t, config.Config{Server: config.Server{Auth: auth}})
	defer func() {
		if err := config.Save(previous); err != nil {
			t.Error(err)
		}
	}()
	t.Setenv("FEIKONG_APP_DIR", t.TempDir())
	store := drainReadStore{audited: make(chan struct{})}
	reader := drainingRead{started: make(chan struct{}), cancelled: make(chan struct{}), release: make(chan struct{})}
	rt := NewRuntime(RuntimeOptions{Dependencies: execution.Dependencies{RemoteCatalog: appremote.NewCatalog(store, reader)}})
	router := gin.New()
	router.GET("/workspaces/:workspaceID/file", rt.RemoteFileHandler())
	req := httptest.NewRequest(http.MethodGet, "/workspaces/docs/file?path=hello", nil)
	req.Header.Set("Authorization", "Bearer "+generateToken(auth.Username))
	done := make(chan struct{})
	go func() { defer close(done); router.ServeHTTP(httptest.NewRecorder(), req) }()
	wait := func(ch chan struct{}) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(3 * time.Second):
			t.Fatal("timeout waiting for reader")
		}
	}
	wait(reader.started)
	rt.BeginShutdown()
	wait(reader.cancelled)
	select {
	case <-rt.shutdownDone:
		t.Fatal("closed runtime before read drained")
	default:
	}
	close(reader.release)
	wait(done)
	wait(store.audited)
	if err := rt.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}

type oversizedRead struct{}

func (oversizedRead) ReadFile(context.Context, remote.ReadTarget, string) ([]byte, error) {
	return nil, port.ErrFileTooLarge
}

func TestRemoteFileReportsSizeLimitAfterAuthorizedRead(t *testing.T) {
	previous := config.Get()
	auth := config.ServerAuth{Enabled: true, Username: "reader", Password: t.TempDir(), Secret: t.TempDir()}
	saveHandlerConfig(t, config.Config{Server: config.Server{Auth: auth}})
	t.Cleanup(func() {
		if err := config.Save(previous); err != nil {
			t.Error(err)
		}
	})
	store := drainReadStore{audited: make(chan struct{})}
	rt := NewRuntime(RuntimeOptions{Dependencies: execution.Dependencies{RemoteCatalog: appremote.NewCatalog(store, oversizedRead{})}})
	defer rt.Close()
	router := gin.New()
	router.GET("/workspaces/:workspaceID/file", rt.RemoteFileHandler())
	req := httptest.NewRequest(http.MethodGet, "/workspaces/docs/file?path=large.img", nil)
	req.Header.Set("Authorization", "Bearer "+generateToken(auth.Username))
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	if response.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status=%d, want 413: %s", response.Code, response.Body.String())
	}
	select {
	case <-store.audited:
	default:
		t.Fatal("rejected read was not audited")
	}
}
