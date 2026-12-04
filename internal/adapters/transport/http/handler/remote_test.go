package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"fkteams/internal/app/config"
	appremote "fkteams/internal/app/remote"
	"fkteams/internal/domain/remote"
	"github.com/gin-gonic/gin"
)

func TestRemotePrincipalRequiresVerifiedLogin(t *testing.T) {
	rt := Runtime{}
	rt.RemoteCatalog = appremote.NewCatalog(nil, nil)
	router := gin.New()
	router.GET("/inventory", func(c *gin.Context) {
		if chain := rt.remotePrincipal(c); chain != nil {
			OK(c, chain)
		}
	})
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
			var data struct{ Data []remote.Principal }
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
	body := run(generateToken(auth.Username), 200)
	var result struct{ Data []remote.Principal }
	if err := json.Unmarshal([]byte(body), &result); err != nil || len(result.Data) != 1 || result.Data[0].ID != auth.Username {
		t.Fatal("unexpected remote actor")
	}
}
