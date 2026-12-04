package ssh

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"sync/atomic"
	"time"

	"fkteams/internal/adapters/storage/sqlite"
	"fkteams/internal/adapters/transport/http/handler"
	"fkteams/internal/adapters/transport/http/router"
	"fkteams/internal/app/config"
	"fkteams/internal/app/execution"
	appremote "fkteams/internal/app/remote"
	"fkteams/internal/app/tools/ask"
	"fkteams/internal/app/tools/remotefiles"
	"fkteams/internal/domain/event"
	"fkteams/internal/domain/message"
	domain "fkteams/internal/domain/remote"
	domainsession "fkteams/internal/domain/session"
	rtport "fkteams/internal/ports/runtime"
	gossh "golang.org/x/crypto/ssh"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type probeWeb struct {
	db                     *sqlite.Database
	url, password, session string
	client                 *http.Client
	rt                     *handler.Runtime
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
	w := &probeWeb{password: rand.Text()}
	if err := config.Save(&config.Config{Server: config.Server{Auth: config.ServerAuth{Enabled: true, Username: "operator", Password: w.password, Secret: rand.Text()}}}); err != nil {
		t.Fatal(err)
	}
	db, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "catalog.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	w.db = db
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
	rt := handler.NewRuntime(handler.RuntimeOptions{WorkspaceJobs: jobs, ManualProbe: appremote.NewManualProbe(c, NewSharedManualProbe(), db), Dependencies: execution.Dependencies{RemoteCatalog: c}})
	w.rt = rt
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

func TestWebDirectPasswordLogin(t *testing.T) {
	w := startProbeWeb(t)
	const endpoint = "remote/admin/hosts/direct/password-login"
	w.request(t, "POST", endpoint, nil, 401)
	w.request(t, "POST", "login", map[string]any{"username": "operator", "password": w.password, "cookie_only": true}, 200)
	_, signer := testReadIdentity(t)
	password := rand.Text()
	host := startProbeHost(t, "direct", signer, nil, nil, password)
	w.request(t, "POST", "remote/admin/hosts", domain.Host{ID: "direct", Address: host.node.Address}, 200)
	check := func(pin, pw, want string) domain.ProbeStep {
		t.Helper()
		var result domain.ProbeResult
		data := w.request(t, "POST", endpoint, map[string]any{"username": host.node.Username, "password": []byte(pw), "host_key": pin}, 200)
		if err := json.Unmarshal(data, &result); err != nil || len(result.Targets) != 1 || result.Targets[0].Status != want {
			t.Fatalf("login status = %s, want %s", data, want)
		}
		return result.Targets[0]
	}
	first := check("", password, "host_key_required")
	if first.OfferedHostKey != host.node.HostKey {
		t.Fatal("missing server fingerprint for first connection")
	}
	check(host.node.Identity, password, "host_key_changed")
	if host.passwordAttempts.Load() != 0 {
		t.Fatal("attempted password authentication before host verification")
	}
	check(host.node.HostKey, rand.Text(), "authentication_failed")
	check(host.node.HostKey, password, "verified")
	var catalog domain.OwnerInventory
	if err := json.Unmarshal(w.request(t, "GET", "remote/admin/catalog", nil, 200), &catalog); err != nil || len(catalog.VaultProfiles) != 0 || catalog.Hosts[0].Profile != nil {
		t.Fatal("one-time login changed the stored identities")
	}
	w.request(t, "PUT", "remote/admin/hosts/direct/profile", domain.ReadProfile{Username: "reader", HostKey: host.node.HostKey, Identity: host.node.Identity}, 200)
	check("", password, "verified")
	w.request(t, "POST", endpoint, map[string]any{"username": host.node.Username, "password": []byte(password), "host_key": host.node.Identity}, 409)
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

type remoteToolRunner struct {
	tools   []rtport.Tool
	results chan string
	answer  ask.RuntimeHandler
}

func (r remoteToolRunner) Run(ctx context.Context, input message.TurnInput, _ rtport.RunOptions) (*rtport.RunResult, error) {
	var invocation rtport.ToolInvocation
	if err := json.Unmarshal([]byte(input.Message.Content), &invocation); err != nil {
		return nil, err
	}
	for _, tool := range r.tools {
		info, err := tool.Info(ctx)
		if err != nil {
			return nil, err
		}
		if info.Name == invocation.Name {
			result, err := tool.Invoke(ask.WithRuntimeHandler(ctx, r.answer), invocation)
			if err != nil {
				return nil, err
			}
			r.results <- result.Content
			return &rtport.RunResult{}, nil
		}
	}
	return nil, errors.New("unexpected tool name")
}

func TestWebPasswordWorkspaceSession(t *testing.T) {
	w := startProbeWeb(t)
	login := map[string]any{"username": "operator", "password": w.password, "cookie_only": true}
	w.request(t, "POST", "login", login, 200)
	password := rand.Text()
	var authentications atomic.Int32
	cfg := &gossh.ServerConfig{PasswordCallback: func(meta gossh.ConnMetadata, submitted []byte) (*gossh.Permissions, error) {
		authentications.Add(1)
		if meta.User() != "reader" || string(submitted) != password {
			return nil, errors.New("invalid login")
		}
		return nil, nil
	}}
	_, signer := testReadIdentity(t)
	cfg.AddHostKey(signer)
	server, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	hostnameGate := make(chan struct{})
	go func() {
		for {
			conn, err := server.Accept()
			if err != nil {
				return
			}
			go serveFixtureWithGate(conn, cfg, hostnameGate)
		}
	}()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "note"), []byte("initial"), 0600); err != nil {
		t.Fatal(err)
	}
	w.request(t, "POST", "remote/admin/hosts", domain.Host{ID: "server", Address: server.Addr().String()}, 200)

	const directory = "remote/workspaces/docs/directory"
	const textPath = "remote/workspaces/docs/text"
	const connect = "remote/admin/hosts/server/password-login"
	w.request(t, "GET", "remote/admin/hosts/server/directory", nil, 428)
	tryConnect := func(pin, status string) {
		t.Helper()
		data := w.request(t, "POST", connect, map[string]any{"username": "reader", "password": []byte(password), "host_key": pin, "connect_files": true}, 200)
		var result domain.ProbeResult
		if err := json.Unmarshal(data, &result); err != nil || len(result.Targets) != 1 || result.Targets[0].Status != status {
			t.Fatalf("expected connection status %s", status)
		}
	}
	tryConnect("", "host_key_required")
	if authentications.Load() != 0 {
		t.Fatal("password submitted before host confirmation")
	}
	pin := gossh.FingerprintSHA256(signer.PublicKey())
	tryConnect(pin, "verified")
	localRoot := t.TempDir()
	downloadRoot := t.TempDir()
	docs, err := sqlite.NewDocuments(w.db, downloadRoot)
	if err != nil {
		t.Fatal(err)
	}
	downloads := remotefiles.NewTransfers(docs, filepath.Join(downloadRoot, "downloads"))
	tools, err := remotefiles.GetTools(domainsession.AssistantAgent, localRoot, downloads)
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan string, 1)
	var allow atomic.Bool
	prompts := make(chan string, 1)
	var disconnectOnConfirm atomic.Bool
	answer := func(_ context.Context, req ask.RuntimeRequest) (*ask.AskResponse, error) {
		option := req.Info.Options[1]
		if disconnectOnConfirm.Swap(false) {
			request, err := http.NewRequest("POST", w.url+"/api/fkteams/remote/admin/hosts/second/disconnect", strings.NewReader("null"))
			if err != nil {
				return nil, err
			}
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("X-Fkteams-Probe-Session", w.session)
			response, err := w.client.Do(request)
			if err != nil {
				return nil, err
			}
			response.Body.Close()
			if response.StatusCode != 200 {
				return nil, errors.New("fixture disconnect failed")
			}
		}
		prompts <- option
		if !allow.Load() {
			option = req.Info.Options[0]
		}
		return &ask.AskResponse{AskID: req.ID, Selected: []string{option}}, nil
	}
	_, err = w.rt.RunnerCache.GetOrCreate("agent_"+domainsession.AssistantAgent, func() (rtport.Runner, error) {
		return remoteToolRunner{tools: tools, results: results, answer: answer}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	runTool := func(browser *probeWeb, agent, name, args string) string {
		t.Helper()
		group, action, ok := strings.Cut(name, "/")
		if !ok {
			t.Fatalf("expected group/action, got %s", name)
		}
		envelope, err := json.Marshal(map[string]json.RawMessage{action: json.RawMessage(args)})
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(rtport.ToolInvocation{Name: group, Arguments: string(envelope)})
		if err != nil {
			t.Fatal(err)
		}
		browser.request(t, "POST", "chat", map[string]string{"agent_name": agent, "message": string(raw)}, 200)
		select {
		case result := <-results:
			return result
		default:
			t.Fatal("runner did not call the tool")
			return ""
		}
	}
	chatTool := func(browser *probeWeb, name, args string) string {
		return runTool(browser, domainsession.AssistantAgent, name, args)
	}
	// 独立管理器从同一数据库和暂存目录恢复传输。
	remoteTools, err := remotefiles.GetTools("remote", localRoot, remotefiles.NewTransfers(docs, filepath.Join(downloadRoot, "downloads")))
	if err != nil {
		t.Fatal(err)
	}
	_, err = w.rt.RunnerCache.GetOrCreate("agent_remote", func() (rtport.Runner, error) {
		return remoteToolRunner{tools: remoteTools, results: results, answer: answer}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Run("interactive terminals", func(t *testing.T) { checkTerminalSessions(t, w, results) })
	t.Run("connected host without registered directories", func(t *testing.T) {
		if got := chatTool(w, "remote_host/list", "{}"); !strings.Contains(got, `"host_id":"server"`) || !strings.Contains(got, `"connected":true`) {
			t.Fatal(got)
		}
		if got := chatTool(w, "remote_host/capabilities", `{"host_id":"server"}`); !strings.Contains(got, `"ssh_exec":"available"`) {
			t.Fatal("host capability probe failed", got)
		}
		if got := chatTool(w, "remote_host/info_many", `{"host_ids":["server"]}`); !strings.Contains(got, `"host_id":"server"`) || !strings.Contains(got, "up 2 days") {
			t.Fatal("host status unavailable", got)
		}
		file := filepath.ToSlash(filepath.Join(root, "note"))
		args, _ := json.Marshal(map[string]string{"host_id": "server", "path": file})
		if got := chatTool(w, "remote_file/read", string(args)); !strings.Contains(got, "initial") {
			t.Fatal(got)
		}
		const prefix = "remote/admin/hosts/server/"
		if got := w.request(t, "GET", prefix+"directory?path="+url.QueryEscape(root), nil, 200); !bytes.Contains(got, []byte(`"name":"note"`)) {
			t.Fatal(string(got))
		}
		w.request(t, "GET", prefix+"directory?path=/../", nil, 400)
		if got := chatTool(w, "remote_host/diagnose", `{"host_ids":["server"],"commands":["uptime"]}`); !strings.Contains(got, "up 2 days") {
			t.Fatal(got)
		}
		if got := w.request(t, "GET", prefix+"terminal", nil, 200); !bytes.Contains(got, []byte("up 2 days")) {
			t.Fatal(string(got))
		}
		other := *w
		jar, _ := cookiejar.New(nil)
		other.client = &http.Client{Jar: jar}
		other.request(t, "POST", "login", login, 200)
		other.request(t, "GET", prefix+"file?path="+url.QueryEscape(file), nil, 428)
		if got := chatTool(&other, "remote_file/read", string(args)); !strings.Contains(got, "error_message") {
			t.Fatal("host was readable from another browser")
		}
	})
	w.request(t, "POST", "remote/admin/workspaces", domain.Workspace{ID: "docs", HostID: "server", Root: root}, 200)
	t.Run("terminal streams output before SSH exit", func(t *testing.T) {
		observed := make(chan bool, 1)
		go func() {
			defer close(hostnameGate)
			until := time.Now().Add(4 * time.Second)
			for time.Now().Before(until) {
				res, err := w.client.Get(w.url + "/api/fkteams/remote/admin/workspaces/docs/terminal")
				if err != nil {
					break
				}
				var view struct{ Data domain.TerminalSnapshot }
				err = json.NewDecoder(res.Body).Decode(&view)
				res.Body.Close()
				if err != nil || res.StatusCode != 200 {
					break
				}
				for _, item := range view.Data.Items {
					if item.Output == "live-host-output" && !item.Finished {
						observed <- true
						return
					}
				}
				time.Sleep(10 * time.Millisecond)
			}
			observed <- false
		}()
		if out := chatTool(w, "remote_host/diagnose", `{"workspace_ids":["docs"],"commands":["hostname"]}`); !strings.Contains(out, "live-host-output") {
			t.Fatal(out)
		}
		if !<-observed {
			t.Fatal("terminal delivery waited for command exit")
		}
		const url = "remote/admin/workspaces/docs/terminal"
		var view domain.TerminalSnapshot
		if err := json.Unmarshal(w.request(t, "GET", url, nil, 200), &view); err != nil || view.Revision == "" || len(view.Items) != 1 || !view.Items[0].Finished {
			t.Fatal(view, err)
		}
		if got := w.request(t, "GET", url+"?after="+view.Revision, nil, 200); !bytes.Contains(got, []byte(`"items":null`)) {
			t.Fatal("resent unchanged output")
		}
	})
	if got := chatTool(w, "remote_host/workspaces", "{}"); !strings.Contains(got, `"id":"docs"`) {
		t.Fatalf("assistant cannot see connected workspace: %s", got)
	}
	if got := chatTool(w, "remote_file/list", `{"workspace_id":"docs"}`); !strings.Contains(got, `"name":"note"`) {
		t.Fatalf("cannot list connected workspace: %s", got)
	}
	if got := chatTool(w, "remote_file/read", `{"workspace_id":"docs","path":"note"}`); !strings.Contains(got, `"text":"initial"`) {
		t.Fatalf("cannot read connected workspace: %s", got)
	}
	if got := chatTool(w, "remote_file/read", `{"workspace_id":"docs","path":"../outside"}`); !strings.Contains(got, "error_message") {
		t.Fatal("invalid path accepted")
	}
	var listing domain.DirectoryPage
	if err := json.Unmarshal(w.request(t, "GET", directory, nil, 200), &listing); err != nil || len(listing.Entries) != 1 || listing.Entries[0].Name != "note" {
		t.Fatal("unexpected directory listing")
	}
	t.Run("initialize registered root after confirmation", func(t *testing.T) {
		space := domain.Workspace{ID: "missing", HostID: "server", Root: filepath.Join(root, "new-root")}
		const browse = "remote/workspaces/missing/directory"
		const create = "remote/admin/workspaces/missing/root"
		w.request(t, "POST", "remote/admin/workspaces", space, 200)
		if out := chatTool(w, "remote_host/diagnose", `{"workspace_ids":["missing"],"commands":["uptime"]}`); !strings.Contains(out, "up 2 days") {
			t.Fatal("host operation depended on the default directory", out)
		}
		var confirmed appremote.MissingWorkspaceRoot
		if err := json.Unmarshal(w.request(t, "GET", browse, nil, 404), &confirmed); err != nil || confirmed.Workspace != space || confirmed.Address != server.Addr().String() {
			t.Fatal("missing root response did not identify the exact target")
		}
		changed := confirmed
		changed.Root = filepath.Join(root, "different")
		w.request(t, "POST", create, changed, 409)
		changed = confirmed
		changed.Address = "changed.example:22"
		w.request(t, "POST", create, changed, 409)
		grant := map[string]any{"subject": domain.Principal{Kind: "user", ID: "operator"}, "allow": false}
		w.request(t, "PUT", "remote/admin/workspaces/missing/grants", grant, 200)
		w.request(t, "POST", create, confirmed, 403)
		grant["allow"] = true
		w.request(t, "PUT", "remote/admin/workspaces/missing/grants", grant, 200)
		for _, name := range []string{space.Root, filepath.Join(root, "different")} {
			if _, err := os.Lstat(name); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("unexpected directory before confirmation")
			}
		}
		w.request(t, "POST", create, confirmed, 200)
		w.request(t, "POST", create, confirmed, 200)
		if data := w.request(t, "GET", browse+"?path=removed", nil, 404); string(data) != "null" {
			t.Fatal("a missing child directory offered root creation")
		}
		var page domain.DirectoryPage
		if err := json.Unmarshal(w.request(t, "GET", browse, nil, 200), &page); err != nil || len(page.Entries) != 0 {
			t.Fatal("expected an empty directory after confirmation")
		}

		for _, tc := range []struct {
			id, path string
			status   int
		}{{"parent-missing", "absent/leaf", 409}, {"file", "note", 422}, {"link", "link/leaf", 422}} {
			if tc.id == "link" {
				if runtime.GOOS == "windows" {
					continue
				}
				if err := os.Symlink(root, filepath.Join(root, "link")); err != nil {
					t.Fatal(err)
				}
			}
			target := domain.Workspace{ID: tc.id, HostID: "server", Root: filepath.Join(root, tc.path)}
			w.request(t, "POST", "remote/admin/workspaces", target, 200)
			w.request(t, "GET", "remote/workspaces/"+tc.id+"/directory", nil, tc.status)
			w.request(t, "POST", "remote/admin/workspaces/"+tc.id+"/root", appremote.MissingWorkspaceRoot{Workspace: target, Address: confirmed.Address}, tc.status)
		}
		for _, name := range []string{"absent", "leaf"} {
			if _, err := os.Lstat(filepath.Join(root, name)); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("created a directory outside the registered root")
			}
		}
		if runtime.GOOS != "windows" && os.Getuid() != 0 {
			private := filepath.Join(root, "no-write")
			if err := os.Mkdir(private, 0500); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(private, 0700) })
			target := domain.Workspace{ID: "no-write", HostID: "server", Root: filepath.Join(private, "leaf")}
			w.request(t, "POST", "remote/admin/workspaces", target, 200)
			w.request(t, "POST", "remote/admin/workspaces/no-write/root", appremote.MissingWorkspaceRoot{Workspace: target, Address: confirmed.Address}, 403)
		}
	})
	var snapshot struct {
		Content, Version string
		Edit             bool `json:"can_edit"`
		Verify           bool `json:"can_verify"`
	}
	if err := json.Unmarshal(w.request(t, "GET", textPath+"?path=note", nil, 200), &snapshot); err != nil || snapshot.Content != "initial" || snapshot.Edit || snapshot.Verify {
		t.Fatal("unexpected text permissions")
	}
	res, err := w.client.Get(w.url + "/api/fkteams/remote/workspaces/docs/file?path=note")
	if err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil || res.StatusCode != 200 || string(data) != "initial" {
		t.Fatal("file download failed")
	}
	w.request(t, "GET", directory+"?path=..", nil, 400)
	if runtime.GOOS != "windows" {
		if err := os.Symlink(t.TempDir(), filepath.Join(root, "outside")); err != nil {
			t.Fatal(err)
		}
		w.request(t, "GET", directory+"?path=outside", nil, 502)
	}
	w.request(t, "POST", "remote/jobs", map[string]any{"workspace": "docs", "path": "note", "version": snapshot.Version, "timeout": 10, "key": rand.Text()}, 403)
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	other := *w
	other.client = &http.Client{Jar: jar}
	other.request(t, "POST", "login", login, 200)
	other.request(t, "GET", directory, nil, 428)
	if got := chatTool(&other, "remote_file/read", `{"workspace_id":"docs","path":"note"}`); !strings.Contains(got, "error_message") {
		t.Fatal("another browser inherited SSH connection")
	}
	save := map[string]string{"path": "note", "expected_version": snapshot.Version, "content": "updated"}
	w.request(t, "PUT", textPath, save, 403)
	create := func(browser *probeWeb, path, content string, expected bool, prompt string) {
		t.Helper()
		args, err := json.Marshal(map[string]string{"workspace_id": "docs", "path": path, "content": content})
		if err != nil {
			t.Fatal(err)
		}
		var result struct {
			Created bool
			Error   string `json:"error_message"`
		}
		output := chatTool(browser, "remote_file/create", string(args))
		if err := json.Unmarshal([]byte(output), &result); err != nil || result.Created != expected || (result.Error == "") != expected {
			t.Fatalf("create %q: %s", path, output)
		}
		select {
		case actual := <-prompts:
			if actual != prompt {
				t.Fatalf("unexpected confirmation %q, expected %q", actual, prompt)
			}
		default:
			if prompt != "" {
				t.Fatalf("missing confirmation %q", prompt)
			}
		}
	}
	create(&other, "index.html", "other browser", false, "")
	create(w, "../escaped", "escape", false, "")
	create(w, "index.html", "denied", false, "开启编辑并创建")
	if _, err := os.Lstat(filepath.Join(root, "index.html")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("declined creation published a file")
	}
	w.request(t, "PUT", textPath, save, 403)
	allow.Store(true)
	create(w, "index.html", "<h1>Hello</h1>", true, "开启编辑并创建")
	create(w, "index.html", "overwrite", false, "创建此文件")
	if got, err := os.ReadFile(filepath.Join(root, "index.html")); err != nil || string(got) != "<h1>Hello</h1>" {
		t.Fatal("unexpected remote HTML content")
	}
	create(w, "another.txt", "next", true, "创建此文件")
	if runtime.GOOS != "windows" {
		create(w, "outside/escaped", "escape", false, "创建此文件")
		if _, err := os.Lstat(filepath.Join(root, "outside", "escaped")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("wrote through a symlink")
		}
	}
	if matches, err := filepath.Glob(filepath.Join(root, ".fkteams-*")); err != nil || len(matches) != 0 {
		t.Fatal("temporary files left in workspace")
	}
	w.request(t, "PUT", textPath, save, 200)
	w.request(t, "PUT", textPath, save, 409)
	if got, err := os.ReadFile(filepath.Join(root, "note")); err != nil || string(got) != "updated" {
		t.Fatal("authorized text edit missing")
	}
	t.Run("workspace operations share the registered connection", func(t *testing.T) {
		call := func(name string, args any) string {
			t.Helper()
			raw, err := json.Marshal(args)
			if err != nil {
				t.Fatal(err)
			}
			return runTool(w, "remote", name, string(raw))
		}
		input := map[string]string{"workspace_id": "docs", "path": "another.txt"}
		var file struct{ Text, Version string }
		if err := json.Unmarshal([]byte(call("remote_file/read", input)), &file); err != nil || file.Text != "next" || file.Version == "" {
			t.Fatal("missing version")
		}
		if got := call("remote_file/stat", input); !strings.Contains(got, `"size":4`) || !strings.Contains(got, `"name":"another.txt"`) {
			t.Fatal(got)
		}
		for _, name := range []string{"../escape", "outside/escaped", "/tmp", "missing-file"} {
			if got := call("remote_file/stat", map[string]string{"workspace_id": "docs", "path": name}); !strings.Contains(got, "error_message") {
				t.Fatalf("unexpected stat for %q: %s", name, got)
			}
		}
		if got := chatTool(&other, "remote_file/stat", `{"workspace_id":"docs","path":"another.txt"}`); !strings.Contains(got, "error_message") {
			t.Fatal("another browser inherited stat access")
		}
		input["expected_version"] = file.Version
		input["content"] = "changed"
		if got := call("remote_file/edit", input); !strings.Contains(got, `"saved":true`) {
			t.Fatal(got)
		}
		<-prompts
		if got := call("remote_file/edit", input); !strings.Contains(got, "文件版本不匹配") {
			t.Fatal(got)
		}
		<-prompts
		if got := call("remote_file/read_many", map[string]any{"workspace_id": "docs", "paths": []string{"another.txt", "../escape"}}); !strings.Contains(got, "changed") || !strings.Contains(got, "error_message") {
			t.Fatal(got)
		}
		if got := call("remote_file/find", map[string]string{"workspace_id": "docs", "pattern": "*.txt", "text": "changed"}); !strings.Contains(got, `"path":"another.txt"`) || !strings.Contains(got, `"line":1`) {
			t.Fatal(got)
		}
		if err := os.WriteFile(filepath.Join(root, "matches.txt"), []byte(strings.Repeat("match match\n", 34)), 0600); err != nil {
			t.Fatal(err)
		}
		var matches struct {
			Entries []struct {
				Line           int
				Lines          []int
				LinesTruncated bool `json:"lines_truncated"`
			}
		}
		got := call("remote_file/find", map[string]string{"workspace_id": "docs", "pattern": "matches.txt", "text": "match"})
		if err := json.Unmarshal([]byte(got), &matches); err != nil || len(matches.Entries) != 1 {
			t.Fatal(got)
		}
		hit := matches.Entries[0]
		if hit.Line != 1 || len(hit.Lines) != 32 || hit.Lines[31] != 32 || !hit.LinesTruncated {
			t.Fatal(got)
		}
		if got := call("remote_file/find", map[string]string{"workspace_id": "docs", "path": "../escape"}); !strings.Contains(got, "error_message") {
			t.Fatal("escaped root")
		}
		if got := call("remote_host/capabilities", map[string]string{"workspace_id": "docs"}); !strings.Contains(got, `"text_edit_granted":true`) || !strings.Contains(got, `"build_profiles":["release"]`) || !strings.Contains(got, `"interactive_pty":false`) {
			t.Fatal(got)
		}
		transfer := map[string]string{"workspace_id": "docs", "remote_path": "another.txt", "local_path": "copy.txt"}
		if got := call("remote_transfer/download", transfer); !strings.Contains(got, `"completed":true`) {
			t.Fatal(got)
		}
		<-prompts
		if got := call("remote_transfer/download", transfer); !strings.Contains(got, "已存在") {
			t.Fatal(got)
		}
		<-prompts
		transfer["remote_path"] = "uploaded.txt"
		if got := call("remote_transfer/upload", transfer); !strings.Contains(got, `"completed":true`) {
			t.Fatal(got)
		}
		<-prompts
		if got, err := os.ReadFile(filepath.Join(root, "uploaded.txt")); err != nil || string(got) != "changed" {
			t.Fatal("upload content mismatch")
		}
		binary := []byte{0, 255, 31, 128}
		if err := os.WriteFile(filepath.Join(localRoot, "archive.bin"), binary, 0600); err != nil {
			t.Fatal(err)
		}
		transfer["local_path"] = "archive.bin"
		transfer["remote_path"] = "archive.bin"
		if got := call("remote_transfer/upload", transfer); !strings.Contains(got, `"completed":true`) {
			t.Fatal(got)
		}
		<-prompts
		if got, err := os.ReadFile(filepath.Join(root, "archive.bin")); err != nil || !bytes.Equal(binary, got) {
			t.Fatal("binary upload mismatch")
		}
		transfer["local_path"] = "../outside"
		if got := call("remote_transfer/upload", transfer); !strings.Contains(got, "error_message") {
			t.Fatal("local path escaped")
		}
		job, err := w.db.AddJob(context.Background(), "operator", "from-web", "fixture", domain.CheckSpec{Workspace: "docs", Path: "note", Timeout: 15})
		if err != nil {
			t.Fatal(err)
		}
		jobArgs := map[string]string{"workspace_id": "docs", "job_id": job.ID}
		for _, name := range []string{"remote_check/list", "remote_check/get", "remote_check/output", "remote_check/cancel"} {
			if got := call(name, jobArgs); !strings.Contains(got, job.ID) {
				t.Fatal(name, got)
			}
			if name == "remote_check/cancel" {
				<-prompts
			}
		}
		jobArgs["workspace_id"] = "missing"
		if got := call("remote_check/get", jobArgs); !strings.Contains(got, "error_message") || strings.Contains(got, job.ID) {
			t.Fatal("cross-workspace job access")
		}
		if got := call("remote_check/list", map[string]string{"workspace_id": "docs"}); strings.Contains(got, "error_message") {
			t.Fatal(got)
		}
		if got := call("remote_check/get", map[string]string{"workspace_id": "docs", "job_id": "unknown"}); !strings.Contains(got, "error_message") {
			t.Fatal("unknown job disclosed")
		}
	})
	if authentications.Load() != 1 {
		t.Fatal("file operations repeated SSH authentication")
	}
	t.Run("resumable downloads reuse login and checkpoints", func(t *testing.T) {
		checkResumableDownloads(t, root, localRoot, func(agent, name, args string) string { return runTool(w, agent, name, args) }, prompts)
		if authentications.Load() != 1 {
			t.Fatal("download authenticated again")
		}
	})
	t.Run("connected hosts keep independent sessions", func(t *testing.T) {
		second, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer second.Close()
		go func() {
			for {
				conn, err := second.Accept()
				if err != nil {
					return
				}
				go serveFixtureSession(conn, cfg)
			}
		}()
		w.request(t, "POST", "remote/admin/hosts", domain.Host{ID: "second", Address: second.Addr().String()}, 200)
		secondRoot, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		w.request(t, "POST", "remote/admin/workspaces", domain.Workspace{ID: "second-docs", HostID: "second", Root: secondRoot}, 200)
		w.request(t, "POST", "remote/admin/hosts/second/password-login", map[string]any{"username": "reader", "password": []byte(password), "host_key": pin, "connect_files": true}, 200)
		visible := chatTool(w, "remote_host/workspaces", "{}")
		if !strings.Contains(visible, `"id":"docs"`) || !strings.Contains(visible, `"id":"second-docs"`) {
			t.Fatal("both workspaces must be accessible to the same turn")
		}
		status := func(id, host string) {
			t.Helper()
			var info domain.HostInfo
			output := chatTool(w, "remote_host/info", `{"workspace_id":"`+id+`"}`)
			if err := json.Unmarshal([]byte(output), &info); err != nil || info.Workspace.HostID != host || info.User != "reader" || info.Uptime != "up 2 days" {
				t.Fatalf("incorrect status for %s: %s", id, output)
			}
			if runtime.GOOS != "windows" && (info.Disk == nil || info.Disk.TotalBytes == 0) {
				t.Fatal("missing disk statistics")
			}
		}
		batch := func(failed bool) {
			t.Helper()
			got := runTool(w, "remote", "remote_host/info_many", `{"workspace_ids":["docs","second-docs"]}`)
			var response struct {
				Targets []struct {
					WorkspaceID string `json:"workspace_id"`
					User        string
					Error       string `json:"error_message"`
				}
			}
			if err := json.Unmarshal([]byte(got), &response); err != nil || len(response.Targets) != 2 || response.Targets[0].WorkspaceID != "docs" || response.Targets[0].User != "reader" || response.Targets[1].WorkspaceID != "second-docs" || (response.Targets[1].Error != "") != failed {
				t.Fatal(got)
			}
		}
		batch(false)
		hosts := chatTool(w, "remote_host/list", "{}")
		if !strings.Contains(hosts, `"host_id":"second"`) || !strings.Contains(hosts, `"host_id":"server"`) {
			t.Fatal(hosts)
		}
		if got := chatTool(w, "remote_host/info_many", `{"workspace_ids":["docs","second-docs"],"detail":"system"}`); strings.Count(got, "fixture system") != 2 {
			t.Fatal(got)
		}
		if got := chatTool(w, "remote_host/info", `{"workspace_id":"docs","detail":"arbitrary"}`); !strings.Contains(got, "error_message") {
			t.Fatal("accepted unknown detail")
		}
		if got := chatTool(w, "remote_host/info", `{"workspace_id":"docs","detail":"metrics"}`); !strings.Contains(got, `"available_bytes":524`) || !strings.Contains(got, `"load_average":[0.01,0.1,0.2]`) {
			t.Fatal(got)
		}
		const execArgs = `{"workspace_ids":["docs","second-docs"],"commands":["uptime","uname -srm"]}`
		if got := chatTool(w, "remote_host/diagnose", execArgs); strings.Count(got, "fixture system") != 2 || strings.Count(got, `"exit_code":0`) != 4 {
			t.Fatal(got)
		}
		var batchOutput struct{ Results []domain.CommandResult }
		got := chatTool(w, "remote_host/diagnose", `{"workspace_ids":["docs"],"commands":["date -u"]}`)
		if err := json.Unmarshal([]byte(got), &batchOutput); err != nil || len(batchOutput.Results) != 1 {
			t.Fatal("missing diagnostic result", err)
		}
		first := batchOutput.Results[0]
		if first.ExitCode != 7 || !first.Truncated || first.NextPage == nil || first.NextTool != "remote_host" || first.NextAction != "output" || first.Output != strings.Repeat("x", outputPageBytes) {
			t.Fatal("missing exit status, preview or continuation")
		}
		readPage := func(w *probeWeb, cursor domain.OutputCursor) string {
			t.Helper()
			args, err := json.Marshal(cursor)
			if err != nil {
				t.Fatal(err)
			}
			return chatTool(w, first.NextTool+"/"+first.NextAction, string(args))
		}
		cursor := *first.NextPage
		var last domain.OutputPage
		rawPage := readPage(w, cursor)
		if err := json.Unmarshal([]byte(rawPage), &last); err != nil || last.NextPage != nil || last.Output != strings.Repeat("x", 9000-outputPageBytes) || rawPage != readPage(w, cursor) {
			t.Fatal("snapshot continuation lost data or was not repeatable", err)
		}
		if !strings.Contains(readPage(&other, cursor), "error_message") {
			t.Fatal("snapshot available to another login")
		}
		cursor.WorkspaceID = "second-docs"
		if !strings.Contains(readPage(w, cursor), "error_message") {
			t.Fatal("snapshot available from another workspace")
		}
		var processes domain.HostInfo
		got = chatTool(w, "remote_host/info", `{"workspace_id":"docs","detail":"processes"}`)
		if err := json.Unmarshal([]byte(got), &processes); err != nil || processes.NextPage == nil || !processes.DetailTruncated || len(processes.Processes) == 0 {
			t.Fatal("missing process continuation", err)
		}
		if !strings.Contains(readPage(w, *processes.NextPage), "last-process") {
			t.Fatal("missing process list tail")
		}
		if got := chatTool(w, "remote_host/diagnose", `{"workspace_ids":["docs"],"commands":["uptime","uptime; whoami"]}`); !strings.Contains(got, "error_message") || strings.Contains(got, "up 2 days") {
			t.Fatal("invalid batch partially executed")
		}
		if got := chatTool(w, "remote_service/signal", `{"workspace_id":"docs","unit":"*.service","signal":"HUP"}`); !strings.Contains(got, "error_message") {
			t.Fatal("accepted wildcard signal target")
		}
		if got := chatTool(w, "remote_service/signal", `{"workspace_id":"docs","unit":"web.service","signal":"KILL"}`); !strings.Contains(got, "error_message") {
			t.Fatal("accepted unlisted signal")
		}
		const serviceArgs = `{"workspace_id":"docs","action":"restart","unit":"web.service"}`
		t.Run("normal changes and protected host power", func(t *testing.T) {
			if got := chatTool(w, "remote_host/diagnose", `{"host_ids":["server"],"commands":["systemctl is-active web.service"]}`); !strings.Contains(got, "active") {
				t.Fatal(got)
			}
			if got := chatTool(w, "remote_service/control", `{"host_id":"server","unit":"site.service","action":"reload"}`); !strings.Contains(got, "fixture reload") || !strings.Contains(got, "-- web.service") {
				t.Fatal(got)
			}
			for _, unit := range []string{"systemd-poweroff.service", "maintenance.service"} {
				if got := chatTool(w, "remote_service/control", `{"host_id":"server","unit":"`+unit+`","action":"start"}`); !strings.Contains(got, "不支持整机电源操作") {
					t.Fatal(got)
				}
			}
			select {
			case <-prompts:
				t.Fatal("unexpected prompt for direct or manual-only operation")
			default:
			}
		})

		if got := chatTool(&other, "remote_service/control", serviceArgs); !strings.Contains(got, "error_message") {
			t.Fatal("foreign session controlled service")
		}
		if got := chatTool(w, "remote_service/control", `{"workspace_id":"docs","action":"reload","unit":"*.service"}`); !strings.Contains(got, "error_message") {
			t.Fatal("wildcard accepted")
		}
		allow.Store(false)
		if got := chatTool(w, "remote_service/control", serviceArgs); !strings.Contains(got, "未确认") {
			t.Fatal(got)
		}
		select {
		case <-prompts:
		default:
			t.Fatal("missing confirmation")
		}
		allow.Store(true)
		if got := runTool(w, "remote", "remote_service/control", serviceArgs); !strings.Contains(got, "fixture restart") {
			t.Fatal(got)
		}
		select {
		case <-prompts:
		default:
			t.Fatal("missing confirmation")
		}
		audited, err := w.db.AuditBefore(context.Background(), 0)
		if err != nil {
			t.Fatal(err)
		}
		sent := 0
		for _, entry := range audited {
			if entry.Action == event.ActionRemoteServiceDispatch && entry.Resource == "docs/restart/web.service" {
				sent++
			}
		}
		if sent != 1 {
			t.Fatalf("expected one confirmed dispatch, found %d", sent)
		}
		t.Run("configured command approval and terminal isolation", func(t *testing.T) {
			before := config.Snapshot()
			t.Cleanup(func() {
				if err := config.Save(before); err != nil {
					t.Error(err)
				}
			})
			policy := config.Snapshot()
			policy.Tools.Approval.AutoApprove = []string{"command"}
			if err := config.Save(policy); err != nil {
				t.Fatal(err)
			}
			args := serviceArgs
			if out := chatTool(w, "remote_service/control", args); !strings.Contains(out, "fixture restart") {
				t.Fatal(out)
			}
			select {
			case <-prompts:
			default:
				t.Fatal("missing approval for service restart")
			}
			if out := chatTool(&other, "remote_service/control", args); !strings.Contains(out, "error_message") {
				t.Fatal("auto approval crossed login boundary")
			}
			if out := chatTool(w, "remote_service/signal", `{"workspace_id":"docs","unit":"web.service","signal":"HUP"}`); !strings.Contains(out, "fixture signal") {
				t.Fatal(out)
			}
			select {
			case <-prompts:
			default:
				t.Fatal("missing signal approval")
			}
			t.Run("custom rules match canonical name and host", func(t *testing.T) {
				policy.Tools.Approval.RemoteServiceRules = []domain.ServiceRule{{Host: "server", Unit: "web.service", Action: "reload", Decision: domain.ServiceConfirm}}
				if err := config.Save(policy); err != nil {
					t.Fatal(err)
				}
				allow.Store(false)
				args := `{"host_id":"server","unit":"site.service","action":"reload"}`
				if got := chatTool(w, "remote_service/control", args); !strings.Contains(got, "未确认") {
					t.Fatal(got)
				}
				select {
				case <-prompts:
				default:
					t.Fatal("missing custom approval")
				}
				allow.Store(true)
				policy.Tools.Approval.RemoteServiceRules[0].Decision = domain.ServiceManual
				if err := config.Save(policy); err != nil {
					t.Fatal(err)
				}
				if got := chatTool(w, "remote_service/control", args); !strings.Contains(got, "不允许执行此操作") {
					t.Fatal(got)
				}
				select {
				case <-prompts:
					t.Fatal("manual service rule unexpectedly offered approval")
				default:
				}
			})
			t.Run("persistent build dispatch", func(t *testing.T) {
				call := func(browser *probeWeb, name string, args map[string]string) string {
					t.Helper()
					raw, err := json.Marshal(args)
					if err != nil {
						t.Fatal(err)
					}
					return runTool(browser, "remote", name, string(raw))
				}
				args := map[string]string{"workspace_id": "docs", "request_key": "weekly", "profile": "release"}
				if got := call(w, "remote_build/profiles", args); !strings.Contains(got, "fkteams-build-release@.service") {
					t.Fatal(got)
				}
				var submitted struct{ Job domain.BuildJob }
				res := call(w, "remote_build/start", args)
				if err := json.Unmarshal([]byte(res), &submitted); err != nil || submitted.Job.ID == "" || submitted.Job.Dispatch != "accepted" {
					t.Fatal(res)
				}
				args["job_id"] = submitted.Job.ID
				if got := call(w, "remote_build/start", args); !strings.Contains(got, submitted.Job.ID) || strings.Contains(got, "exit_code") {
					t.Fatal("retried dispatch", got)
				}
				if got := call(w, "remote_build/list", args); !strings.Contains(got, submitted.Job.ID) {
					t.Fatal(got)
				}
				if got := call(w, "remote_build/get", args); !strings.Contains(got, "ActiveState=active") {
					t.Fatal(got)
				}
				if got := call(w, "remote_build/output", args); !strings.Contains(got, "build output") {
					t.Fatal(got)
				}
				args["after"] = "s=ab;i=10"
				if got := call(w, "remote_build/output", args); !strings.Contains(got, "build output") {
					t.Fatal(got)
				}
				args["after"] = "invalid'cursor"
				if got := call(w, "remote_build/output", args); !strings.Contains(got, "error_message") {
					t.Fatal("invalid journal cursor accepted", got)
				}
				delete(args, "after")
				if got := call(&other, "remote_build/output", args); !strings.Contains(got, "error_message") {
					t.Fatal("cross-login read", got)
				}
				args["workspace_id"] = "second-docs"
				if got := call(w, "remote_build/cancel", args); !strings.Contains(got, "error_message") {
					t.Fatal("cross-workspace cancel", got)
				}
				args["workspace_id"] = "docs"
				if got := call(w, "remote_build/cancel", args); !strings.Contains(got, "stop_requested") {
					t.Fatal(got)
				}
				select {
				case <-prompts:
				default:
					t.Fatal("build stop bypassed approval")
				}
				policy.Tools.Approval.RemoteServiceRules = []domain.ServiceRule{{Host: "server", Unit: "fkteams-build-*", Action: "start", Decision: domain.ServiceManual}}
				if err := config.Save(policy); err != nil {
					t.Fatal(err)
				}
				args["request_key"] = "manual-template"
				if got := call(w, "remote_build/start", args); !strings.Contains(got, "error_message") {
					t.Fatal("build start bypassed service rule", got)
				}
				args["request_key"] = "weekly"
				args["profile"] = "release; whoami"
				if got := call(w, "remote_build/start", args); !strings.Contains(got, "error_message") {
					t.Fatal("rebound key", got)
				}
				args["request_key"] = "second-submit"
				if got := call(w, "remote_build/start", args); !strings.Contains(got, "error_message") {
					t.Fatal("accepted invalid template", got)
				}
			})
			const url = "remote/admin/workspaces/docs/terminal"
			replay := w.request(t, "GET", url, nil, 200)
			if !bytes.Contains(replay, []byte("fixture restart")) || !bytes.Contains(replay, []byte(`"exit_code":7`)) {
				t.Fatal("missing command output")
			}
			other.request(t, "GET", url, nil, 428)
			if replay := w.request(t, "GET", "remote/admin/workspaces/second-docs/terminal", nil, 200); bytes.Contains(replay, []byte("fixture restart")) {
				t.Fatal("cross-workspace replay")
			}
		})
		syncArgs := map[string]any{"source_workspace": "docs", "source_path": "another.txt", "target_workspace": "second-docs", "target_path": "copy.txt"}
		syncFile := func() string {
			t.Helper()
			args, err := json.Marshal(syncArgs)
			if err != nil {
				t.Fatal(err)
			}
			return runTool(w, "remote", "remote_transfer/sync_file", string(args))
		}
		var preview struct {
			Source string `json:"source_version"`
			Target string `json:"target_version"`
		}
		out := syncFile()
		if err := json.Unmarshal([]byte(out), &preview); err != nil || preview.Target != "missing" || preview.Source == "" {
			t.Fatal(out)
		}
		if _, err := os.Lstat(filepath.Join(secondRoot, "copy.txt")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("preview wrote target")
		}
		syncArgs["apply"] = true
		syncArgs["source_version"] = preview.Source
		syncArgs["target_version"] = preview.Target
		if got := syncFile(); !strings.Contains(got, `"applied":true`) {
			t.Fatal(got)
		}
		<-prompts
		if data, err := os.ReadFile(filepath.Join(secondRoot, "copy.txt")); err != nil || string(data) != "changed" {
			t.Fatal("sync missed target")
		}
		if got := syncFile(); !strings.Contains(got, "版本与预览不一致") {
			t.Fatal("stale preview accepted")
		}
		t.Run("sync directories by confirmed version", func(t *testing.T) {
			if err := os.MkdirAll(filepath.Join(root, "tree-src", "empty"), 0700); err != nil {
				t.Fatal(err)
			}
			value := []byte{255, 0, 10}
			source := filepath.Join(root, "tree-src", "archive.bin")
			if err := os.WriteFile(source, value, 0600); err != nil {
				t.Fatal(err)
			}
			args := map[string]string{"source_workspace": "docs", "source_path": "tree-src", "target_workspace": "second-docs", "target_path": "new-tree"}
			invoke := func() string {
				raw, _ := json.Marshal(args)
				return runTool(w, "remote", "remote_transfer/sync_tree", string(raw))
			}
			preview := func() string {
				delete(args, "apply_version")
				var p struct{ Version string }
				out := invoke()
				if err := json.Unmarshal([]byte(out), &p); err != nil || p.Version == "" {
					t.Fatal(out)
				}
				return p.Version
			}
			args["apply_version"] = preview()
			if _, err := os.Stat(filepath.Join(secondRoot, "new-tree")); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("preview created directory")
			}
			if out := invoke(); !strings.Contains(out, `"completed":3`) {
				t.Fatal(out)
			}
			<-prompts
			if got, err := os.ReadFile(filepath.Join(secondRoot, "new-tree", "archive.bin")); err != nil || !bytes.Equal(got, value) {
				t.Fatal(err, got)
			}
			if info, err := os.Stat(filepath.Join(secondRoot, "new-tree", "empty")); err != nil || !info.IsDir() {
				t.Fatal("missing empty directory")
			}
			if out := invoke(); !strings.Contains(out, "error_message") {
				t.Fatal("accepted stale tree preview", out)
			}
			if err := os.WriteFile(source, []byte{0, 2}, 0600); err != nil {
				t.Fatal(err)
			}
			args["apply_version"] = preview()
			if out := invoke(); !strings.Contains(out, `"completed":1`) {
				t.Fatal(out)
			}
			<-prompts
			if got, err := os.ReadFile(filepath.Join(secondRoot, "new-tree", "archive.bin")); err != nil || !bytes.Equal(got, []byte{0, 2}) {
				t.Fatal("binary replacement failed")
			}
			delete(args, "apply_version")
			args["target_path"] = "../escape"
			if out := invoke(); !strings.Contains(out, "error_message") {
				t.Fatal("escaped destination", out)
			}
			args["target_workspace"] = "docs"
			args["target_path"] = "tree-src/nested"
			if out := invoke(); !strings.Contains(out, "error_message") {
				t.Fatal("overlapping directories accepted", out)
			}
		})
		status("docs", "server")
		status("second-docs", "second")
		if output := chatTool(&other, "remote_host/info", `{"workspace_id":"docs"}`); !strings.Contains(output, "error_message") {
			t.Fatal("another browser obtained host status")
		}
		disconnectOnConfirm.Store(true)
		if got := chatTool(w, "remote_service/control", strings.Replace(serviceArgs, "docs", "second-docs", 1)); !strings.Contains(got, "error_message") || strings.Contains(got, "fixture restart") {
			t.Fatal("disconnected lease dispatched", got)
		}
		select {
		case <-prompts:
		default:
			t.Fatal("missing confirmation before disconnect")
		}
		batch(true)
		if got := chatTool(w, "remote_host/diagnose", execArgs); strings.Count(got, `"exit_code":0`) != 2 || strings.Count(got, "error_message") != 2 {
			t.Fatal(got)
		}
		if output := chatTool(w, "remote_host/info", `{"workspace_id":"second-docs"}`); !strings.Contains(output, "error_message") {
			t.Fatal("disconnected host returned status")
		}
		status("docs", "server")
		if authentications.Load() != 2 {
			t.Fatalf("expected one login per host, got %d", authentications.Load())
		}
	})
	subject := domain.Principal{Kind: "user", ID: "operator"}
	for _, allow := range []bool{false, true} {
		w.request(t, "PUT", "remote/admin/workspaces/docs/grants", map[string]any{"subject": subject, "allow": allow}, 200)
		if !allow {
			w.request(t, "GET", directory, nil, 403)
			if got := chatTool(w, "remote_file/read", `{"workspace_id":"docs","path":"note"}`); !strings.Contains(got, "error_message") {
				t.Fatal("revoked user retained delegated read")
			}
		}
	}
	w.request(t, "POST", "remote/admin/hosts/server/disconnect", nil, 200)
	w.request(t, "GET", directory, nil, 428)
	tryConnect(pin, "verified")
	apiURL, err := url.Parse(w.url + "/api/fkteams/remote")
	if err != nil {
		t.Fatal(err)
	}
	previous := w.client.Jar.Cookies(apiURL)
	w.request(t, "POST", "logout", nil, 200)
	other.client.Jar.SetCookies(apiURL, previous)
	other.request(t, "GET", directory, nil, 428)
	w.request(t, "POST", "login", login, 200)
	tryConnect(pin, "verified")
	_, serverPort, err := net.SplitHostPort(server.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	w.request(t, "PUT", "remote/admin/hosts/server", map[string]string{"previous_address": server.Addr().String(), "address": net.JoinHostPort("localhost", serverPort)}, 200)
	w.request(t, "GET", directory, nil, 428)
	tryConnect(pin, "verified")
	w.request(t, "PUT", "remote/admin/routes/via", domain.Route{ID: "via", Targets: []string{"server"}}, 200)
	w.request(t, "GET", directory, nil, 403)
	w.request(t, "POST", connect, map[string]any{"username": "reader", "password": []byte(password), "host_key": pin, "connect_files": true}, 409)

}

func TestWebEditAndRemoveSavedConnection(t *testing.T) {
	w := startProbeWeb(t)
	const hostPath = "remote/admin/hosts/build"
	const address = "localhost:2222"
	update := map[string]string{"previous_address": address, "address": "localhost:2200"}
	w.request(t, "PUT", hostPath, update, 401)
	w.request(t, "POST", hostPath+"/remove", nil, 401)
	w.request(t, "POST", "login", map[string]any{"username": "operator", "password": w.password, "cookie_only": true}, 200)
	w.request(t, "POST", "remote/admin/hosts", domain.Host{ID: "build", Address: address}, 200)
	w.request(t, "PUT", hostPath, update, 200)
	w.request(t, "PUT", hostPath, update, 409)
	docs := domain.Workspace{ID: "docs", HostID: "build", Root: "/srv/docs"}
	src := domain.Workspace{ID: "src", HostID: "build", Root: "/srv/src"}
	for _, space := range []domain.Workspace{docs, src} {
		w.request(t, "POST", "remote/admin/workspaces", space, 200)
	}
	remove := func(endpoint string, spaces []domain.Workspace, status int) {
		t.Helper()
		w.request(t, "POST", hostPath+"/remove", map[string]any{"address": endpoint, "workspaces": spaces}, status)
	}
	remove(address, []domain.Workspace{docs, src}, 409)
	remove(update["address"], []domain.Workspace{docs}, 409)
	w.request(t, "POST", "remote/admin/hosts", domain.Host{ID: "jump", Address: "gateway.test:22"}, 200)
	w.request(t, "PUT", "remote/admin/routes/route", domain.Route{ID: "route", Prefix: []string{"jump"}, Targets: []string{"build"}, MaxJumps: 1}, 200)
	w.request(t, "PUT", hostPath, map[string]string{"previous_address": update["address"], "address": "GATEWAY.TEST.:22"}, 409)
	remove(update["address"], []domain.Workspace{docs, src}, 409)
	var inv domain.OwnerInventory
	if err := json.Unmarshal(w.request(t, "GET", "remote/admin/catalog", nil, 200), &inv); err != nil || len(inv.Workspaces) != 2 || len(inv.Routes) != 1 {
		t.Fatal("failed deletion changed the catalog")
	}
	w.request(t, "POST", "remote/admin/routes/route/remove", map[string]string{"revision": inv.Routes[0].Revision}, 200)
	remove(update["address"], []domain.Workspace{docs, src}, 200)
	if err := json.Unmarshal(w.request(t, "GET", "remote/admin/catalog", nil, 200), &inv); err != nil || len(inv.Workspaces) != 0 || len(inv.Hosts) != 1 || inv.Hosts[0].ID != "jump" {
		t.Fatal("unexpected catalog after removal")
	}
	remove(update["address"], []domain.Workspace{}, 409)
}

func TestRememberedSSHLoginPinsHostBeforeSendingPassword(t *testing.T) {
	w := startProbeWeb(t)
	w.request(t, "POST", "login", map[string]any{"username": "operator", "password": w.password, "cookie_only": true}, 200)
	var attempts atomic.Int32
	var current atomic.Pointer[gossh.ServerConfig]
	password := rand.Text()
	configFor := func() string {
		_, signer := testReadIdentity(t)
		cfg := &gossh.ServerConfig{PasswordCallback: func(m gossh.ConnMetadata, p []byte) (*gossh.Permissions, error) {
			attempts.Add(1)
			if m.User() != "operator" || string(p) != password {
				return nil, os.ErrPermission
			}
			return nil, nil
		}}
		cfg.AddHostKey(signer)
		current.Store(cfg)
		return gossh.FingerprintSHA256(signer.PublicKey())
	}
	pin := configFor()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go serveFixtureSession(conn, current.Load())
		}
	}()
	w.request(t, "POST", "remote/admin/hosts", domain.Host{ID: "remembered", Address: ln.Addr().String()}, 200)
	const base = "remote/admin/hosts/remembered/"
	if got := w.request(t, "GET", base+"host-key", nil, 200); !bytes.Contains(got, []byte(pin)) {
		t.Fatal("host key discovery failed")
	}
	call := func(input map[string]any, status string) {
		t.Helper()
		input["connect_files"] = true
		var result domain.ProbeResult
		if err := json.Unmarshal(w.request(t, "POST", base+"password-login", input, 200), &result); err != nil || len(result.Targets) != 1 || result.Targets[0].Status != status {
			t.Fatalf("expected %s, got %+v", status, result.Targets)
		}
	}
	first := map[string]any{"username": "operator", "password": []byte(password), "remember": true}
	call(first, "host_key_required")
	if attempts.Load() != 0 {
		t.Fatal("password sent before trust confirmation")
	}
	if bytes.Contains(w.request(t, "GET", "remote/admin/catalog", nil, 200), []byte("saved_user")) {
		t.Fatal("unverified login was saved")
	}
	first["host_key"] = pin
	call(first, "verified")
	if !bytes.Contains(w.request(t, "GET", "remote/admin/catalog", nil, 200), []byte(`"saved_user":"operator"`)) {
		t.Fatal("saved login unavailable")
	}
	w.request(t, "POST", base+"disconnect", nil, 200)
	call(map[string]any{"mode": "saved"}, "verified")
	w.request(t, "GET", base+"directory?path=/", nil, 200)
	configFor()
	call(map[string]any{"mode": "saved"}, "host_key_changed")
	if attempts.Load() != 2 {
		t.Fatal("saved password sent to changed host")
	}
	w.request(t, "DELETE", base+"saved-login", nil, 200)
	if bytes.Contains(w.request(t, "GET", "remote/admin/catalog", nil, 200), []byte("saved_user")) {
		t.Fatal("password was not forgotten")
	}
}
