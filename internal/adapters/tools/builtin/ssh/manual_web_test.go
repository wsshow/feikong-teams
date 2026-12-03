package ssh

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fkteams/internal/adapters/storage/sqlite"
	"fkteams/internal/adapters/transport/http/handler"
	"fkteams/internal/adapters/transport/http/router"
	"fkteams/internal/app/config"
	"fkteams/internal/app/execution"
	appremote "fkteams/internal/app/remote"
	domain "fkteams/internal/domain/remote"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

type probeWeb struct {
	url, owner, password, session string
	client                        *http.Client
}

func startProbeWeb(t *testing.T) *probeWeb {
	t.Helper()
	t.Setenv("FEIKONG_APP_DIR", t.TempDir())
	before := config.Get()
	t.Cleanup(func() {
		if err := config.Save(before); err != nil {
			t.Error(err)
		}
	})
	w := &probeWeb{owner: rand.Text(), password: rand.Text()}
	if err := config.Save(&config.Config{Server: config.Server{Auth: config.ServerAuth{Enabled: true, Username: "operator", Password: w.password, Secret: rand.Text()}}}); err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	c := appremote.NewCatalog(db, WorkspaceReader{})
	jobs := appremote.NewJobs(c, db)
	if err := jobs.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := jobs.Stop(context.Background()); err != nil {
			t.Error(err)
		}
	})
	rt := handler.NewRuntime(handler.RuntimeOptions{WorkspaceJobs: jobs, RemoteOwnerDigest: sha256.Sum256([]byte(w.owner)), ManualProbe: appremote.NewManualProbe(c, NewSharedManualProbe(), db), Dependencies: execution.Dependencies{RemoteCatalog: c}})
	t.Cleanup(rt.Close)
	r, err := router.InitWithRuntime(nil, rt)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	w.url = srv.URL
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	w.client = &http.Client{Jar: jar}
	return w
}
func (w *probeWeb) request(t *testing.T, method, path string, payload any, want int) json.RawMessage {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(method, w.url+"/api/fkteams/"+path, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Fkteams-Remote-Owner", w.owner)
	req.Header.Set("X-Fkteams-Probe-Session", w.session)
	res, err := w.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != want {
		t.Fatalf("%s %s: status %d", method, path, res.StatusCode)
	}
	var result struct{ Data json.RawMessage }
	if err := json.NewDecoder(res.Body).Decode(&result); err != nil {
		t.Fatal(err)
	}
	return result.Data
}

func TestWebVaultAndThreeHopPasswordLogin(t *testing.T) {
	w := startProbeWeb(t)
	w.request(t, "POST", "login", map[string]any{"username": "operator", "password": w.password, "cookie_only": true}, 200)
	const admin = "remote/admin/"
	_, signer := testReadIdentity(t)
	pw := rand.Text()
	a := startProbeHost(t, "alpha", signer, nil, nil, pw)
	b := startProbeHost(t, "beta", signer, nil, nil, pw)
	middle := startProbeHost(t, "middle", signer, []string{a.node.Address, b.node.Address}, nil, pw)
	entry := startProbeHost(t, "entry", signer, []string{middle.node.Address}, nil, pw)
	key := make([]byte, 32)
	rand.Read(key)
	for _, h := range []*testProbeHost{entry, middle, a, b} {
		w.request(t, "POST", admin+"hosts", domain.Host{ID: h.node.ID, Address: h.node.Address}, 200)
		w.request(t, "PUT", admin+"vault/"+h.node.ID, map[string]any{"kind": "password", "secret": []byte(pw), "vault_key": key, "username": h.node.Username, "host_key": h.node.HostKey}, 200)
	}
	req := map[string]any{"max_jumps": 2, "prefix": []string{"entry", "middle"}, "targets": []string{"alpha", "beta"}}
	w.request(t, "POST", admin+"route-probe", req, 422)
	w.session = hex.EncodeToString(key[:16])
	req["vault_key"] = key
	var status domain.ProbeResult
	if err := json.Unmarshal(w.request(t, "POST", admin+"route-probe", req, 200), &status); err != nil {
		t.Fatal(err)
	}
	if len(status.Prefix) != 2 || len(status.Targets) != 2 {
		t.Fatal("incomplete route")
	}
	for _, s := range append(status.Prefix, status.Targets...) {
		if s.Status != "verified" {
			t.Fatal(s)
		}
	}
	if entry.accepts.Load() != 1 || middle.accepts.Load() != 1 {
		t.Fatal("shared prefix opened twice")
	}
	var view domain.OwnerInventory
	data := w.request(t, "GET", admin+"catalog", nil, 200)
	if err := json.Unmarshal(data, &view); err != nil {
		t.Fatal(err)
	}
	if len(view.VaultProfiles) != 4 || bytes.Contains(data, []byte(pw)) || bytes.Contains(data, []byte("sealed")) {
		t.Fatal("invalid public vault inventory")
	}
	checkReuse := func(outer, inner bool) {
		t.Helper()
		var r domain.ProbeResult
		if err := json.Unmarshal(w.request(t, "POST", admin+"route-probe", req, 200), &r); err != nil {
			t.Fatal(err)
		}
		if !((r.Prefix[0].Reused == outer) && (r.Prefix[1].Reused == inner) && r.Targets[0].Status == "verified") {
			t.Fatal(r)
		}
	}
	checkReuse(true, true)
	req["vault_key"] = make([]byte, 32)
	w.request(t, "POST", admin+"route-probe", req, 422)
	req["vault_key"] = key
	for _, v := range view.VaultProfiles {
		if v.HostID == "middle" {
			w.request(t, "PUT", admin+"vault/middle", map[string]any{"kind": "password", "secret": []byte(pw), "vault_key": key, "username": v.Username, "host_key": v.HostKey, "revision": v.Revision}, 200)
		}
	}
	checkReuse(true, false)
	w.request(t, "POST", admin+"probe-session/close", nil, 200)
	checkReuse(false, false)
	w.request(t, "PUT", admin+"routes/build", map[string]any{"max_jumps": 2, "prefix": []string{"entry", "middle"}, "targets": []string{"alpha", "beta"}}, 200)
	if err := json.Unmarshal(w.request(t, "GET", admin+"catalog", nil, 200), &view); err != nil || len(view.Routes) != 1 {
		t.Fatal("expected saved route")
	}
	route := view.Routes[0]
	saved := map[string]any{"route": route.ID, "revision": route.Revision, "targets": []string{"beta"}, "vault_key": key}
	if err := json.Unmarshal(w.request(t, "POST", admin+"route-probe", saved, 200), &status); err != nil || status.Targets[0].Status != "verified" || !status.Prefix[0].Reused {
		t.Fatal("stored route did not verify")
	}
	saved["prefix"] = []string{"entry"}
	w.request(t, "POST", admin+"route-probe", saved, 400)
	delete(saved, "prefix")
	w.request(t, "POST", admin+"routes/build/remove", map[string]string{"revision": route.Revision}, 200)
	w.request(t, "POST", admin+"route-probe", saved, 409)
	p := view.VaultProfiles[0]
	w.request(t, "POST", admin+"vault/"+p.HostID+"/remove", map[string]string{"revision": p.Revision}, 200)
	w.request(t, "POST", admin+"route-probe", req, 400)
}
