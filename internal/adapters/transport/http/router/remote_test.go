package router

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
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
		request("POST", "/api/fkteams/remote/admin/hosts/server/terminals", key, 403)
		request("POST", "/api/fkteams/remote/admin/hosts/server/terminals/shell/follow-up", key, 403)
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

func TestWebOwnerLifecycle(t *testing.T) {
	t.Setenv("FEIKONG_APP_DIR", t.TempDir())
	prev := config.Get()
	defer func() {
		if err := config.Save(prev); err != nil {
			t.Error(err)
		}
	}()
	auth := config.ServerAuth{Enabled: true, Username: "operator", Password: rand.Text(), Secret: rand.Text()}
	if err := config.Save(&config.Config{Server: config.Server{Auth: auth}}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	proof := rand.Text()
	rt := handler.NewRuntime(handler.RuntimeOptions{RemoteOwnerDigest: sha256.Sum256([]byte(proof)), Dependencies: execution.Dependencies{RemoteCatalog: appremote.NewCatalog(db, nil)}})
	defer rt.Close()
	router, err := InitAPIWithRuntime(nil, rt)
	if err != nil {
		t.Fatal(err)
	}
	const prefix = "/api/fkteams/remote/admin/"
	var cookie *http.Cookie
	run := func(method, path, key, body, bearer string, want int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Fkteams-Remote-Owner", key)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s %s returned %d, want %d", method, path, rec.Code, want)
		}
		return rec
	}
	run("GET", prefix+"catalog", proof, "", "", 401)
	login, _ := json.Marshal(map[string]any{"username": auth.Username, "password": auth.Password, "cookie_only": true})
	cookie = run("POST", "/api/fkteams/login", "", string(login), "", 200).Result().Cookies()[0]
	run("GET", prefix+"catalog", "", "", "", 200)
	// 非回环明文 HTTP 在读取密码请求体之前被拒绝。
	run("POST", prefix+"hosts/dev/password-login", "", "{}", "", 400)
	crossSite := httptest.NewRequest("POST", prefix+"hosts", strings.NewReader(`{"id":"dev","address":"localhost:22"}`))
	crossSite.AddCookie(cookie)
	crossSite.Header.Set("Sec-Fetch-Site", "cross-site")
	rejected := httptest.NewRecorder()
	router.ServeHTTP(rejected, crossSite)
	if rejected.Code != http.StatusForbidden {
		t.Fatalf("cross-site admin write returned %d", rejected.Code)
	}
	webToken := cookie.Value
	run("GET", prefix+"catalog", "", "", webToken, 403)
	run("GET", prefix+"catalog", proof, "", webToken, 200)
	if err := rt.RemoteCatalog.SetManager(ctx, auth.Username, true); err != nil {
		t.Fatal(err)
	}
	run("POST", prefix+"hosts", rand.Text(), `{"id":"dev","address":"localhost:22"}`, webToken, 403)
	owner := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		return run(method, prefix+path, "", body, "", 200)
	}
	owner("POST", "hosts", `{"id":"dev","address":"localhost:22"}`)
	fp := "SHA256:" + base64.RawStdEncoding.EncodeToString(make([]byte, 32))
	credential := fmt.Sprintf(`{"id":"shared","fingerprint":%q}`, fp)
	run("POST", prefix+"credentials", "", credential, webToken, 403)
	owner("POST", "credentials", credential)
	owner("PUT", "hosts/dev/profile", fmt.Sprintf(`{"username":"reader","host_key":%q,"credential_id":"shared"}`, fp))
	owner("PUT", "credentials/shared", fmt.Sprintf(`{"version":1,"fingerprint":%q}`, fp))
	run("POST", prefix+"credentials/shared/revoke", proof, `{"version":1}`, "", 409)
	owner("POST", "workspaces", `{"id":"docs","host_id":"dev","root":"/srv/docs"}`)
	var visible struct{ Data []remote.Workspace }
	if err := json.Unmarshal(run("GET", "/api/fkteams/remote/workspaces", "", "", "", 200).Body.Bytes(), &visible); err != nil || len(visible.Data) != 1 || visible.Data[0].ID != "docs" {
		t.Fatal("new personal workspace not visible to creator")
	}

	run("DELETE", prefix+"hosts/dev", proof, "", "", 409)
	owner("PUT", "workspaces/docs/grants", `{"subject":{"kind":"client","id":"client"},"allow":true}`)
	owner("POST", "managers", `{"username":"auditor"}`)
	key := owner("POST", "keys", `{"id":"test","ttl":"1h","subject":{"kind":"client","id":"client"}}`)
	var secret struct{ Data struct{ Token string } }
	if err := json.Unmarshal(key.Body.Bytes(), &secret); err != nil || secret.Data.Token == "" {
		t.Fatal("missing issued key")
	}
	run("GET", prefix+"catalog", proof, "", secret.Data.Token, 403)
	run("POST", prefix+"hosts/dev/password-login", proof, "{}", secret.Data.Token, 403)
	snapshot := owner("GET", "catalog", "")
	var view struct{ Data remote.OwnerInventory }
	if err := json.Unmarshal(snapshot.Body.Bytes(), &view); err != nil || len(view.Data.Workspaces) != 1 || len(view.Data.Hosts) != 1 || view.Data.Hosts[0].Profile == nil || len(view.Data.Workspaces[0].Readers) != 2 || len(view.Data.Managers) != 2 || len(view.Data.Keys) != 1 {
		t.Fatal("incomplete snapshot")
	}
	if strings.Contains(snapshot.Body.String(), secret.Data.Token) || strings.Contains(snapshot.Body.String(), "digest") {
		t.Fatal("credential disclosed in inventory")
	}
	if len(view.Data.Credentials) != 1 || view.Data.Credentials[0].Version != 2 || view.Data.Hosts[0].Profile.CredentialID != "shared" {
		t.Fatal("missing binding in owner inventory")
	}
	run("POST", prefix+"credentials/shared/revoke", proof, `{"version":2}`, secret.Data.Token, 403)
	command := `{"nodes":["dev"],"max_jumps":0}`
	run("GET", prefix+"credentials/shared/status", "", "", webToken, 403)
	run("GET", prefix+"credentials/shared/status", proof, "", secret.Data.Token, 403)
	run("PUT", prefix+"vault/dev", "", command, webToken, 403)
	run("PUT", prefix+"vault/dev", proof, command, secret.Data.Token, 403)
	run("POST", prefix+"route-probe", "", command, webToken, 403)
	run("POST", prefix+"route-probe", proof, command, secret.Data.Token, 403)
	run("POST", prefix+"route-review", "", command, webToken, 403)
	run("POST", prefix+"route-review", proof, command, secret.Data.Token, 403)
	run("POST", prefix+"route-review", proof, `{"nodes":[],"max_jumps":0}`, "", 400)
	var review struct{ Data remote.RouteReview }
	if err := json.Unmarshal(owner("POST", "route-review", command).Body.Bytes(), &review); err != nil || !review.Data.Valid {
		t.Fatal("expected valid directory review")
	}
	owner("POST", "credentials/shared/revoke", `{"version":2}`)
	owner("DELETE", "keys/test", "")
	run("GET", "/api/fkteams/remote/workspaces", "", "", secret.Data.Token, 401)
	owner("POST", "managers/revoke", `{"username":"auditor"}`)
	owner("PUT", "workspaces/docs/grants", `{"subject":{"kind":"client","id":"client"},"allow":false}`)
	owner("DELETE", "workspaces/docs", "")
	owner("DELETE", "hosts/dev", "")
	var audit struct{ Data []remote.AuditEntry }
	rec := owner("GET", "audit", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &audit); err != nil || len(audit.Data) < 2 || audit.Data[0].Actors[0] != (remote.Principal{Kind: "user", ID: auth.Username}) {
		t.Fatal("missing authenticated audit actor")
	}
	if strings.Contains(rec.Body.String(), proof) || strings.Contains(rec.Body.String(), secret.Data.Token) {
		t.Fatal("audit exposed credentials")
	}
	rec = owner("GET", fmt.Sprintf("audit?before=%d", audit.Data[0].Sequence), "")
	var page struct{ Data []remote.AuditEntry }
	if err := json.Unmarshal(rec.Body.Bytes(), &page); err != nil || page.Data[0].Sequence != audit.Data[1].Sequence {
		t.Fatal("incorrect audit cursor")
	}
	if err := config.Save(&config.Config{}); err != nil {
		t.Fatal(err)
	}
	run("GET", prefix+"catalog", "", "", "", 401)
}
