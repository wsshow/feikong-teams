package ssh

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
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
	remoteport "fkteams/internal/ports/remote"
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
	rt := handler.NewRuntime(handler.RuntimeOptions{ManualProbe: appremote.NewManualProbe(c, NewSharedManualProbe(), db), Dependencies: execution.Dependencies{RemoteCatalog: c}})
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

func TestWebPasswordHostSession(t *testing.T) {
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

	const directory = "remote/admin/hosts/server/directory"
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
	tools, err := remotefiles.GetTools(domainsession.AssistantAgent)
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
	remoteTools, err := remotefiles.GetTools("remote")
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
	t.Run("terminal streams output before SSH exit", func(t *testing.T) {
		observed := make(chan bool, 1)
		go func() {
			defer close(hostnameGate)
			until := time.Now().Add(4 * time.Second)
			for time.Now().Before(until) {
				res, err := w.client.Get(w.url + "/api/fkteams/remote/admin/hosts/server/terminal")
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
		if out := chatTool(w, "remote_host/diagnose", `{"host_ids":["server"],"commands":["hostname"]}`); !strings.Contains(out, "live-host-output") {
			t.Fatal(out)
		}
		if !<-observed {
			t.Fatal("terminal delivery waited for command exit")
		}
		const url = "remote/admin/hosts/server/terminal"
		var view domain.TerminalSnapshot
		if err := json.Unmarshal(w.request(t, "GET", url, nil, 200), &view); err != nil || view.Revision == "" || len(view.Items) == 0 || !view.Items[len(view.Items)-1].Finished {
			t.Fatal(view, err)
		}
		if got := w.request(t, "GET", url+"?after="+view.Revision, nil, 200); !bytes.Contains(got, []byte(`"items":null`)) {
			t.Fatal("resent unchanged output")
		}
	})
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	other := *w
	other.client = &http.Client{Jar: jar}
	other.request(t, "POST", "login", login, 200)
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
		w.request(t, "POST", "remote/admin/hosts/second/password-login", map[string]any{"username": "reader", "password": []byte(password), "host_key": pin, "connect_files": true}, 200)
		t.Run("file browser uploads and synchronizes between active server leases", func(t *testing.T) {
			checkBrowserTransfers(t, w, &other, root)
		})

		status := func(id, host string) {
			t.Helper()
			var info domain.HostInfo
			output := chatTool(w, "remote_host/info", `{"host_id":"`+id+`"}`)
			if err := json.Unmarshal([]byte(output), &info); err != nil || info.HostID != host || info.User != "reader" || info.Uptime != "up 2 days" {
				t.Fatalf("incorrect status for %s: %s", id, output)
			}
			if runtime.GOOS != "windows" && (info.Disk == nil || info.Disk.TotalBytes == 0) {
				t.Fatal("missing disk statistics")
			}
		}
		batch := func(failed bool) {
			t.Helper()
			got := runTool(w, "remote", "remote_host/info_many", `{"host_ids":["server","second"]}`)
			var response struct {
				Targets []struct {
					HostID string `json:"host_id"`
					User   string
					Error  string `json:"error_message"`
				}
			}
			if err := json.Unmarshal([]byte(got), &response); err != nil || len(response.Targets) != 2 || response.Targets[0].HostID != "server" || response.Targets[0].User != "reader" || response.Targets[1].HostID != "second" || (response.Targets[1].Error != "") != failed {
				t.Fatal(got)
			}
		}
		batch(false)
		hosts := chatTool(w, "remote_host/list", "{}")
		if !strings.Contains(hosts, `"host_id":"second"`) || !strings.Contains(hosts, `"host_id":"server"`) {
			t.Fatal(hosts)
		}
		if got := chatTool(w, "remote_host/info_many", `{"host_ids":["server","second"],"detail":"system"}`); strings.Count(got, "fixture system") != 2 {
			t.Fatal(got)
		}
		if got := chatTool(w, "remote_host/info", `{"host_id":"server","detail":"arbitrary"}`); !strings.Contains(got, "error_message") {
			t.Fatal("accepted unknown detail")
		}
		if got := chatTool(w, "remote_host/info", `{"host_id":"server","detail":"metrics"}`); !strings.Contains(got, `"available_bytes":524`) || !strings.Contains(got, `"load_average":[0.01,0.1,0.2]`) {
			t.Fatal(got)
		}
		const execArgs = `{"host_ids":["server","second"],"commands":["uptime","uname -srm"]}`
		if got := chatTool(w, "remote_host/diagnose", execArgs); strings.Count(got, "fixture system") != 2 || strings.Count(got, `"exit_code":0`) != 4 {
			t.Fatal(got)
		}
		var batchOutput struct{ Results []domain.CommandResult }
		got := chatTool(w, "remote_host/diagnose", `{"host_ids":["server"],"commands":["date -u"]}`)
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
		cursor.HostID = "second"
		if !strings.Contains(readPage(w, cursor), "error_message") {
			t.Fatal("snapshot available from another host")
		}
		var processes domain.HostInfo
		got = chatTool(w, "remote_host/info", `{"host_id":"server","detail":"processes"}`)
		if err := json.Unmarshal([]byte(got), &processes); err != nil || processes.NextPage == nil || !processes.DetailTruncated || len(processes.Processes) == 0 {
			t.Fatal("missing process continuation", err)
		}
		if !strings.Contains(readPage(w, *processes.NextPage), "last-process") {
			t.Fatal("missing process list tail")
		}
		if got := chatTool(w, "remote_host/diagnose", `{"host_ids":["server"],"commands":["uptime","uptime; whoami"]}`); !strings.Contains(got, "error_message") || strings.Contains(got, "up 2 days") {
			t.Fatal("invalid batch partially executed")
		}
		if got := chatTool(w, "remote_service/signal", `{"host_id":"server","unit":"*.service","signal":"HUP"}`); !strings.Contains(got, "error_message") {
			t.Fatal("accepted wildcard signal target")
		}
		if got := chatTool(w, "remote_service/signal", `{"host_id":"server","unit":"web.service","signal":"KILL"}`); !strings.Contains(got, "error_message") {
			t.Fatal("accepted unlisted signal")
		}
		const serviceArgs = `{"host_id":"server","action":"restart","unit":"web.service"}`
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
		if got := chatTool(w, "remote_service/control", `{"host_id":"server","action":"reload","unit":"*.service"}`); !strings.Contains(got, "error_message") {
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
			if entry.Action == event.ActionRemoteServiceDispatch && entry.Resource == "host:server/restart/web.service" {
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
			if out := chatTool(w, "remote_service/signal", `{"host_id":"server","unit":"web.service","signal":"HUP"}`); !strings.Contains(out, "fixture signal") {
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
			const url = "remote/admin/hosts/server/terminal"
			replay := w.request(t, "GET", url, nil, 200)
			if !bytes.Contains(replay, []byte("fixture restart")) || !bytes.Contains(replay, []byte(`"exit_code":7`)) {
				t.Fatal("missing command output")
			}
			other.request(t, "GET", url, nil, 428)
			if replay := w.request(t, "GET", "remote/admin/hosts/second/terminal", nil, 200); bytes.Contains(replay, []byte("fixture restart")) {
				t.Fatal("cross-host replay")
			}
		})
		disconnectOnConfirm.Store(true)
		if got := chatTool(w, "remote_service/control", strings.Replace(serviceArgs, "server", "second", 1)); !strings.Contains(got, "error_message") || strings.Contains(got, "fixture restart") {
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
		if output := chatTool(w, "remote_host/info", `{"host_id":"second"}`); !strings.Contains(output, "error_message") {
			t.Fatal("disconnected host returned status")
		}
		status("server", "server")
		if authentications.Load() != 2 {
			t.Fatalf("expected one login per host, got %d", authentications.Load())
		}
	})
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
	w.request(t, "GET", directory, nil, 428)
	tryConnect(pin, "verified")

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
	legacy := domain.Workspace{ID: "old-docs", HostID: "build", Root: "/srv/docs"}
	if err := w.db.CreateWorkspace(t.Context(), legacy, nil); err != nil {
		t.Fatal(err)
	}
	remove := func(endpoint string, status int) {
		t.Helper()
		w.request(t, "POST", hostPath+"/remove", map[string]string{"address": endpoint}, status)
	}
	remove(address, 409)
	w.request(t, "POST", "remote/admin/hosts", domain.Host{ID: "jump", Address: "gateway.test:22"}, 200)
	w.request(t, "PUT", "remote/admin/routes/route", domain.Route{ID: "route", Prefix: []string{"jump"}, Targets: []string{"build"}, MaxJumps: 1}, 200)
	w.request(t, "PUT", hostPath, map[string]string{"previous_address": update["address"], "address": "GATEWAY.TEST.:22"}, 409)
	remove(update["address"], 409)
	var inv domain.OwnerInventory
	if err := json.Unmarshal(w.request(t, "GET", "remote/admin/catalog", nil, 200), &inv); err != nil || len(inv.Routes) != 1 {
		t.Fatal("failed deletion changed the catalog")
	}
	w.request(t, "POST", "remote/admin/routes/route/remove", map[string]string{"revision": inv.Routes[0].Revision}, 200)
	remove(update["address"], 200)
	if err := json.Unmarshal(w.request(t, "GET", "remote/admin/catalog", nil, 200), &inv); err != nil || len(inv.Hosts) != 1 || inv.Hosts[0].ID != "jump" {
		t.Fatal("unexpected catalog after removal")
	}
	remove(update["address"], 409)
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

// 目标名称仅由跳板夹具解析，误走直连时文件和终端均无法打开。
func TestWebRoutedHostFilesAndTerminal(t *testing.T) {
	w := startProbeWeb(t)
	const admin = "remote/admin/"
	login := map[string]any{"username": "operator", "password": w.password, "cookie_only": true}
	w.request(t, "POST", "login", login, 200)
	password := rand.Text()
	var targetLogins atomic.Int32
	cfg := &gossh.ServerConfig{PasswordCallback: func(m gossh.ConnMetadata, p []byte) (*gossh.Permissions, error) {
		targetLogins.Add(1)
		if m.User() != "reader" || string(p) != password {
			return nil, os.ErrPermission
		}
		return nil, nil
	}}
	_, signer := testReadIdentity(t)
	cfg.AddHostKey(signer)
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
			go serveFixtureSession(conn, cfg)
		}
	}()
	const endpoint = "routed-target.invalid:22"
	jumpPassword := rand.Text()
	jump := startMappedProbeHost(t, "gateway", signer, []string{endpoint}, nil, map[string]string{endpoint: ln.Addr().String()}, jumpPassword)
	w.request(t, "POST", admin+"hosts", domain.Host{ID: "gateway", Address: jump.node.Address}, 200)
	key := make([]byte, 32)
	rand.Read(key)
	w.request(t, "PUT", admin+"vault/gateway", map[string]any{"kind": "password", "secret": []byte(jumpPassword), "vault_key": key, "username": jump.node.Username, "host_key": jump.node.HostKey}, 200)
	create := map[string]any{"id": "target", "address": endpoint, "jumps": []string{"missing"}}
	w.request(t, "POST", admin+"hosts", create, 409)
	create["jumps"] = []string{"gateway"}
	w.request(t, "POST", admin+"hosts", create, 200)
	path := admin + "hosts/target/"
	var result domain.ProbeResult
	connect := func(args map[string]any, status string) {
		t.Helper()
		data := w.request(t, "POST", path+"password-login", args, 200)
		if err := json.Unmarshal(data, &result); err != nil || len(result.Prefix) != 1 || result.Prefix[0].Status != "verified" || result.Targets[0].Status != status {
			t.Fatalf("unexpected route result: %s", data)
		}
	}
	args := map[string]any{"connect_files": true, "username": "reader", "password": []byte(password), "remember": true, "vault_key": key}
	connect(args, "host_key_required")
	if targetLogins.Load() != 0 {
		t.Fatal("target received password before host confirmation")
	}
	args["host_key"] = result.Targets[0].OfferedHostKey
	connect(args, "verified")
	w.request(t, "GET", path+"directory?path=/", nil, 200)
	terminal := w.request(t, "POST", path+"terminals", nil, 200)
	if !bytes.Contains(terminal, []byte(`"id":`)) {
		t.Fatal("target PTY missing")
	}
	if targetLogins.Load() != 1 || jump.passwordAttempts.Load() != 2 {
		t.Fatal("target session not shared across file and terminal requests")
	}
	var entries []domain.AuditEntry
	if err := json.Unmarshal(w.request(t, "GET", admin+"audit?host=target", nil, 200), &entries); err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, e := range entries {
		if e.Resource != "target" && e.Resource != "host:target" {
			t.Fatal("unrelated host record")
		}
		found[e.Action] = true
	}
	if !found[event.ActionRemoteListDirectory] || !found[event.ActionRemoteTerminalOpen] {
		t.Fatal("missing host activity")
	}
	var inv domain.OwnerInventory
	if err := json.Unmarshal(w.request(t, "GET", admin+"catalog", nil, 200), &inv); err != nil {
		t.Fatal(err)
	}
	rev := inv.Routes[0].Revision
	w.request(t, "PUT", admin+"hosts/target", map[string]any{"address": endpoint, "previous_address": endpoint, "route_revision": "stale", "jumps": []string{}}, 409)
	w.request(t, "GET", path+"directory?path=/", nil, 200)
	w.request(t, "POST", path+"disconnect", nil, 200)
	connect(map[string]any{"mode": "saved", "connect_files": true, "vault_key": key}, "verified")
	// 跳板没有保存登录时，先确认这台跳板的指纹，再使用本次密码。
	w.request(t, "POST", admin+"vault/gateway/remove", map[string]string{"revision": inv.VaultProfiles[0].Revision}, 200)
	w.request(t, "GET", path+"directory?path=/", nil, 428)
	ephemeral := map[string]appremote.JumpLogin{"gateway": {Address: jump.node.Address, Username: "probe", Password: []byte(jumpPassword)}}
	args = map[string]any{"mode": "saved", "connect_files": true, "jump_logins": ephemeral}
	attempts := jump.passwordAttempts.Load()
	data := w.request(t, "POST", path+"password-login", args, 200)
	if err := json.Unmarshal(data, &result); err != nil || result.Prefix[0].Status != "host_key_required" || result.Prefix[0].OfferedHostKey != jump.node.HostKey || jump.passwordAttempts.Load() != attempts {
		t.Fatal("jump credentials must wait for its host key")
	}
	hop := ephemeral["gateway"]
	hop.HostKey = jump.node.HostKey
	ephemeral["gateway"] = hop
	connect(args, "verified")
	ephemeral["not-on-route"] = hop
	w.request(t, "POST", path+"password-login", args, 400)
	// 已记住的跳板登录与目标登录分别按所有者、地址和指纹读取。
	ctx := remoteport.WithAdminAuditActor(context.Background(), domain.Principal{Kind: "user", ID: "operator"})
	gateway := domain.Host{ID: "gateway", Address: jump.node.Address}
	if err := w.db.TrustBrowserHost(ctx, gateway, jump.node.HostKey); err != nil {
		t.Fatal(err)
	}
	if err := w.db.SaveBrowserPassword(ctx, gateway, "probe", jump.node.HostKey, []byte(jumpPassword)); err != nil {
		t.Fatal(err)
	}
	w.request(t, "POST", path+"disconnect", nil, 200)
	connect(map[string]any{"mode": "saved", "connect_files": true}, "verified")
	w.request(t, "PUT", admin+"hosts/gateway", map[string]any{"address": jump.node.Address, "previous_address": jump.node.Address, "jumps": []string{"target"}}, 409)
	w.request(t, "PUT", admin+"hosts/target", map[string]any{"address": endpoint, "previous_address": endpoint, "route_revision": rev, "jumps": []string{}}, 200)
	w.request(t, "GET", path+"directory?path=/", nil, 428)
}
