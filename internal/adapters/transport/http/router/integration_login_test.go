package router

import (
	"crypto/rand"
	"encoding/json"
	"fkteams/internal/adapters/transport/http/handler"
	"fkteams/internal/app/config"
	"fkteams/internal/app/integration"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestIntegrationLoginRequiresAppLogin(t *testing.T) {
	t.Setenv("FEIKONG_APP_DIR", t.TempDir())
	prev := config.Get()
	defer func() {
		if err := config.Save(prev); err != nil {
			t.Error(err)
		}
	}()
	if err := config.Save(&config.Config{}); err != nil {
		t.Fatal(err)
	}
	notice := new(integration.LoginNotice)
	notice.Publish(integration.LoginStatus{State: "pending", QRImage: "fixture"})
	rt := handler.NewRuntime(handler.RuntimeOptions{WeixinLogin: notice})
	defer rt.Close()
	engine, err := InitAPIWithRuntime(nil, rt)
	if err != nil {
		t.Fatal(err)
	}
	call := func(cookie *http.Cookie, method, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if cookie != nil {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		return rec
	}
	const prefix = "/api/fkteams/integration-login/"
	for _, op := range []struct{ method, path string }{{"GET", "weixin"}, {"GET", "copilot"}, {"POST", "copilot/start"}, {"POST", "copilot/check"}, {"DELETE", "copilot"}} {
		if rec := call(nil, op.method, prefix+op.path, ""); rec.Code != 401 || strings.Contains(rec.Body.String(), "fixture") {
			t.Fatal("public integration login")
		}
	}
	auth := config.ServerAuth{Enabled: true, Username: "operator", Password: rand.Text(), Secret: rand.Text()}
	if err := config.Save(&config.Config{Server: config.Server{Auth: auth}}); err != nil {
		t.Fatal(err)
	}
	login, _ := json.Marshal(map[string]any{"username": auth.Username, "password": auth.Password, "cookie_only": true})
	rec := call(nil, "POST", "/api/fkteams/login", string(login))
	if rec.Code != 200 {
		t.Fatal("login failed")
	}
	rec = call(rec.Result().Cookies()[0], "GET", prefix+"weixin", "")
	if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" || !strings.Contains(rec.Body.String(), "fixture") {
		t.Fatal("failed authenticated QR lookup")
	}
}
