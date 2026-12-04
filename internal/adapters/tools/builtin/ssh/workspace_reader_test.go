package ssh

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fkteams/internal/adapters/storage/sqlite"
	appremote "fkteams/internal/app/remote"
	"fkteams/internal/app/tools/ask"
	"fkteams/internal/app/tools/remotefiles"
	rt "fkteams/internal/ports/runtime"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	domain "fkteams/internal/domain/remote"
	"github.com/pkg/sftp"
	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

func testReadIdentity(t *testing.T) (ed25519.PrivateKey, gossh.Signer) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := gossh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return priv, signer
}

func serveFixtureSession(raw net.Conn, cfg *gossh.ServerConfig, options ...sftp.ServerOption) {
	serveFixtureWithGate(raw, cfg, nil, options...)
}

func serveFixtureWithGate(raw net.Conn, cfg *gossh.ServerConfig, gate <-chan struct{}, options ...sftp.ServerOption) {
	defer raw.Close()
	server, incoming, requests, err := gossh.NewServerConn(raw, cfg)
	if err != nil {
		return
	}
	defer server.Close()
	go gossh.DiscardRequests(requests)
	for ch := range incoming {
		if ch.ChannelType() != "session" {
			_ = ch.Reject(gossh.Prohibited, "unsupported")
			continue
		}
		channel, reqs, err := ch.Accept()
		if err != nil {
			return
		}
		go func() {
			defer channel.Close()
			for req := range reqs {
				if req.Type == "pty-req" {
					_ = req.Reply(true, nil)
					continue
				}
				var sub struct{ Name string }
				if gossh.Unmarshal(req.Payload, &sub) != nil {
					_ = req.Reply(false, nil)
					continue
				}
				switch {
				case req.Type == "exec" && serveTerminalFixture(channel, reqs, req, sub.Name):
					return
				case req.Type == "exec" && sub.Name == "hostname" && gate != nil:
					_ = req.Reply(true, nil)
					_, _ = channel.Write([]byte("live-host-output"))
					<-gate
					_, _ = channel.SendRequest("exit-status", false, gossh.Marshal(struct{ Code uint32 }{0}))
				case req.Type == "exec" && strings.HasPrefix(sub.Name, "systemctl --no-pager show --property=Id --value -- "):
					name := strings.TrimPrefix(sub.Name, "systemctl --no-pager show --property=Id --value -- ")
					switch name {
					case "maintenance.service":
						name = "systemd-poweroff.service"
					case "site.service":
						name = "web.service"
					}
					_ = req.Reply(true, nil)
					_, _ = channel.Write([]byte(name + "\n"))
					_, _ = channel.SendRequest("exit-status", false, gossh.Marshal(struct{ Code uint32 }{0}))
				case req.Type == "exec" && strings.Contains(sub.Name, "fkteams-build-"):
					var output string
					switch {
					case strings.Contains(sub.Name, "list-unit-files"):
						output = "fkteams-build-release@.service static\n"
					case strings.Contains(sub.Name, "--no-block start -- fkteams-build-release@"), strings.Contains(sub.Name, "--no-block stop -- fkteams-build-release@"):
					case strings.Contains(sub.Name, "show --property="):
						output = "ActiveState=active\nSubState=running\nInvocationID=fixture\n"
					case strings.HasPrefix(sub.Name, "journalctl ") && strings.Contains(sub.Name, "_SYSTEMD_UNIT=fkteams-build-release@"):
						output = "build output\n-- cursor: s=ab;i=10\n"
					default:
						_ = req.Reply(false, nil)
						return
					}
					_ = req.Reply(true, nil)
					_, _ = channel.Write([]byte(output))
					_, _ = channel.SendRequest("exit-status", false, gossh.Marshal(struct{ Code uint32 }{0}))
				case req.Type == "exec" && (sub.Name == "uptime" || sub.Name == "uname -srm"):
					_ = req.Reply(true, nil)
					output := "up 2 days\n"
					if sub.Name == "uname -srm" {
						output = "fixture system\n"
					}
					_, _ = channel.Write([]byte(output))
					_, _ = channel.SendRequest("exit-status", false, gossh.Marshal(struct{ Code uint32 }{0}))
				case req.Type == "exec" && sub.Name == "systemctl --no-pager is-active -- web.service":
					_ = req.Reply(true, nil)
					_, _ = channel.Write([]byte("active\n"))
					_, _ = channel.SendRequest("exit-status", false, gossh.Marshal(struct{ Code uint32 }{0}))
				case req.Type == "exec" && sub.Name == "systemctl --no-ask-password --no-pager kill --kill-who=main --signal=HUP -- web.service":
					_ = req.Reply(true, nil)
					_, _ = channel.Write([]byte("fixture signal"))
					_, _ = channel.SendRequest("exit-status", false, gossh.Marshal(struct{ Code uint32 }{0}))
				case req.Type == "exec" && sub.Name == "systemctl --no-ask-password --no-pager restart -- web.service":
					_ = req.Reply(true, nil)
					_, _ = channel.Write([]byte("fixture restart"))
					_, _ = channel.SendRequest("exit-status", false, gossh.Marshal(struct{ Code uint32 }{0}))
				case req.Type == "exec" && sub.Name == "systemctl --no-ask-password --no-pager reload -- web.service":
					_ = req.Reply(true, nil)
					_, _ = channel.Write([]byte("fixture reload"))
					_, _ = channel.SendRequest("exit-status", false, gossh.Marshal(struct{ Code uint32 }{0}))
				case req.Type == "exec" && sub.Name == "ps -e -o pid=,comm=":
					_ = req.Reply(true, nil)
					_, _ = channel.Write([]byte(strings.Repeat("1 process-name\n", 600) + "2 last-process\n"))
					_, _ = channel.SendRequest("exit-status", false, gossh.Marshal(struct{ Code uint32 }{0}))
				case req.Type == "exec" && (sub.Name == "LC_ALL=C free -b" || sub.Name == "cat /proc/loadavg"):
					_ = req.Reply(true, nil)
					value := "Mem: 1024 500 100 0 424 524\n"
					if sub.Name == "cat /proc/loadavg" {
						value = "0.01 0.10 0.20 2/300 3000\n"
					}
					_, _ = channel.Write([]byte(value))
					_, _ = channel.SendRequest("exit-status", false, gossh.Marshal(struct{ Code uint32 }{0}))
				case req.Type == "exec" && sub.Name == "date -u":
					_ = req.Reply(true, nil)
					_, _ = channel.Stderr().Write([]byte(strings.Repeat("x", 9000)))
					_, _ = channel.SendRequest("exit-status", false, gossh.Marshal(struct{ Code uint32 }{7}))
				case req.Type == "subsystem" && sub.Name == "sftp":
					_ = req.Reply(true, nil)
					s, err := sftp.NewServer(channel, options...)
					if err == nil {
						_ = s.Serve()
						_ = s.Close()
					}
				default:
					_ = req.Reply(false, nil)
					continue
				}
				return
			}
		}()
	}
}

func TestWorkspaceReaderUsesPinnedIdentityAndSFTP(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("test uses a Unix SSH agent socket")
	}
	root := t.TempDir()
	priv, identity := testReadIdentity(t)
	_, host := testReadIdentity(t)
	socket, err := os.MkdirTemp("", "fkagent")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(socket)
	unix, err := net.Listen("unix", filepath.Join(socket, "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close()
	t.Setenv("SSH_AUTH_SOCK", unix.Addr().String())
	ring := agent.NewKeyring()
	if err := ring.Add(agent.AddedKey{PrivateKey: priv}); err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			conn, err := unix.Accept()
			if err != nil {
				return
			}
			go func() { defer conn.Close(); _ = agent.ServeAgent(ring, conn) }()
		}
	}()
	_, ca := testReadIdentity(t)
	checker := gossh.CertChecker{IsUserAuthority: func(key gossh.PublicKey) bool { return bytes.Equal(key.Marshal(), ca.PublicKey().Marshal()) }}
	cfg := &gossh.ServerConfig{PublicKeyCallback: func(meta gossh.ConnMetadata, key gossh.PublicKey) (*gossh.Permissions, error) {
		if _, ok := key.(*gossh.Certificate); ok {
			return checker.Authenticate(meta, key)
		}
		if meta.User() != "reader" || !bytes.Equal(key.Marshal(), identity.PublicKey().Marshal()) {
			return nil, os.ErrPermission
		}
		return nil, nil
	}}
	cfg.AddHostKey(host)
	sshd, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer sshd.Close()
	go func() {
		for {
			conn, err := sshd.Accept()
			if err != nil {
				return
			}
			go serveFixtureSession(conn, cfg, sftp.ReadOnly())
		}
	}()
	if err := os.WriteFile(filepath.Join(root, "doc"), []byte("published"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	target := domain.ReadTarget{Address: sshd.Addr().String(), Workspace: domain.Workspace{Root: root}, Profile: domain.ReadProfile{Username: "reader", HostKey: gossh.FingerprintSHA256(host.PublicKey()), Identity: gossh.FingerprintSHA256(identity.PublicKey())}}
	t.Run("browser connects with configured SSH agent identity", func(t *testing.T) {
		w := startProbeWeb(t)
		w.request(t, "POST", "login", map[string]any{"username": "operator", "password": w.password, "cookie_only": true}, 200)
		w.request(t, "POST", "remote/admin/hosts", domain.Host{ID: "agent", Address: target.Address}, 200)
		w.request(t, "PUT", "remote/admin/hosts/agent/profile", target.Profile, 200)
		got := w.request(t, "POST", "remote/admin/hosts/agent/password-login", map[string]any{"mode": "agent", "connect_files": true}, 200)
		if !bytes.Contains(got, []byte(`"status":"verified"`)) {
			t.Fatal("SSH agent login unavailable")
		}
		w.request(t, "GET", "remote/admin/hosts/agent/directory?path=/", nil, 200)
	})

	reader := WorkspaceReader{}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	data, err := reader.ReadFile(ctx, target, "doc")
	if err != nil || string(data) != "published" {
		t.Fatalf("read %q: %v", data, err)
	}
	t.Run("Web edits require independent grants and reject stale versions", func(t *testing.T) {
		editHost, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer editHost.Close()
		go func() {
			for {
				conn, err := editHost.Accept()
				if err != nil {
					return
				}
				go serveFixtureSession(conn, cfg)
			}
		}()
		w := startProbeWeb(t)
		w.request(t, "POST", "login", map[string]any{"username": "operator", "password": w.password, "cookie_only": true}, 200)
		const admin = "remote/admin/"
		w.request(t, "POST", admin+"hosts", domain.Host{ID: "target", Address: editHost.Addr().String()}, 200)
		w.request(t, "PUT", admin+"hosts/target/profile", target.Profile, 200)
		w.request(t, "POST", admin+"workspaces", domain.Workspace{ID: "docs", HostID: "target", Root: root}, 200)
		const directory = "remote/workspaces/docs/directory"
		var listing domain.DirectoryPage
		if err := json.Unmarshal(w.request(t, "GET", directory, nil, 200), &listing); err != nil || len(listing.Entries) != 1 || listing.Entries[0].Name != "doc" || listing.Entries[0].Size != 9 {
			t.Fatalf("wrong directory or symlink exposed: %+v %v", listing, err)
		}
		w.request(t, "GET", directory+"?path=link", nil, 502)
		w.request(t, "GET", directory+"?path=../outside", nil, 400)
		w.request(t, "GET", directory+"?path=/etc", nil, 400)
		w.request(t, "GET", directory+"?path=doc", nil, 502)
		bulk := filepath.Join(root, "pages")
		if err := os.Mkdir(bulk, 0700); err != nil {
			t.Fatal(err)
		}
		for i := range 201 {
			if err := os.WriteFile(filepath.Join(bulk, fmt.Sprintf("item-%03d", i)), nil, 0600); err != nil {
				t.Fatal(err)
			}
		}
		first := domain.DirectoryPage{}
		if err := json.Unmarshal(w.request(t, "GET", directory+"?path=pages", nil, 200), &first); err != nil || len(first.Entries) != 200 || first.Next != "item-199" {
			t.Fatal("incorrect directory cursor", first.Next, err)
		}
		last := domain.DirectoryPage{}
		if err := json.Unmarshal(w.request(t, "GET", directory+"?path=pages&after="+first.Next, nil, 200), &last); err != nil || len(last.Entries) != 1 || last.Entries[0].Name != "item-200" || last.Next != "" {
			t.Fatal("incorrect final page", last, err)
		}

		own := map[string]any{"subject": domain.Principal{Kind: "user", ID: "operator"}, "allow": false}
		w.request(t, "PUT", admin+"workspaces/docs/grants", own, 200)
		w.request(t, "GET", directory, nil, 403)

		middle := startProbeHost(t, "middle", identity, []string{editHost.Addr().String()}, nil)
		entry := startProbeHost(t, "entry", identity, []string{middle.node.Address}, nil)
		for _, jump := range []domain.RouteNodeFacts{entry.node, middle.node} {
			w.request(t, "POST", admin+"hosts", domain.Host{ID: jump.ID, Address: jump.Address}, 200)
			w.request(t, "PUT", admin+"hosts/"+jump.ID+"/profile", domain.ReadProfile{Username: jump.Username, Identity: jump.Identity, HostKey: jump.HostKey}, 200)
		}
		w.request(t, "PUT", admin+"routes/edit", map[string]any{"max_jumps": 2, "prefix": []string{"entry", "middle"}, "targets": []string{"target"}}, 200)
		grant := map[string]any{"subject": domain.Principal{Kind: "user", ID: "operator"}, "allow": true}
		w.request(t, "PUT", admin+"workspaces/docs/grants", grant, 200)
		const endpoint = "remote/workspaces/docs/text"
		var initial struct {
			Version string
			CanEdit bool `json:"can_edit"`
		}
		if err := json.Unmarshal(w.request(t, "GET", endpoint+"?path=doc", nil, 200), &initial); err != nil || initial.CanEdit || initial.Version == "" {
			t.Fatal(initial, err)
		}
		policy := domain.JobPolicy{Parallel: 2, Quota: 8, Revision: 1}
		w.request(t, "PUT", admin+"job-policy", policy, 200)
		w.request(t, "PUT", admin+"job-policy", policy, 409)
		var inventory domain.OwnerInventory
		if err := json.Unmarshal(w.request(t, "GET", admin+"catalog", nil, 200), &inventory); err != nil || inventory.JobPolicy.Parallel != 2 || inventory.JobPolicy.Revision != 2 {
			t.Fatal("persisted job policy", err)
		}
		body := map[string]any{"key": "check", "workspace": "docs", "path": "doc", "version": initial.Version, "timeout": 5}
		var job domain.Job
		if err := json.Unmarshal(w.request(t, "POST", "remote/jobs", body, 200), &job); err != nil || job.ID == "" {
			t.Fatal("job not submitted", err)
		}
		var repeated domain.Job
		if err := json.Unmarshal(w.request(t, "POST", "remote/jobs", body, 200), &repeated); err != nil || repeated.ID != job.ID {
			t.Fatal("lost idempotency", err)
		}
		body["path"] = "other"
		w.request(t, "POST", "remote/jobs", body, 409)
		end := time.Now().Add(4 * time.Second)
		for {
			var rows []domain.Job
			if err := json.Unmarshal(w.request(t, "GET", "remote/jobs", nil, 200), &rows); err != nil || len(rows) != 1 {
				t.Fatal("job inventory", err)
			}
			if rows[0].State == domain.Succeeded {
				break
			}
			if time.Now().After(end) {
				t.Fatal("job did not verify", rows[0].State)
			}
			time.Sleep(10 * time.Millisecond)
		}
		spec := domain.CheckSpec{Workspace: "docs", Path: "doc", Version: initial.Version, Timeout: 5}
		steps := []domain.BatchStep{{CheckSpec: spec}, {CheckSpec: spec, After: []int{0}}}
		payload := map[string]any{"key": "batch-test", "steps": steps}
		steps[0].After = []int{1}
		w.request(t, "POST", "remote/jobs/batch", payload, 400)
		steps[0].After = nil
		steps[1].Workspace = "private"
		w.request(t, "POST", "remote/jobs/batch", payload, 403)
		steps[1].Workspace = "docs"
		var batch struct{ ID string }
		if err := json.Unmarshal(w.request(t, "POST", "remote/jobs/batch", payload, 200), &batch); err != nil || batch.ID == "" {
			t.Fatal("missing batch", err)
		}
		end = time.Now().Add(5 * time.Second)
		for {
			var rows []domain.Job
			if err := json.Unmarshal(w.request(t, "GET", "remote/jobs", nil, 200), &rows); err != nil {
				t.Fatal(err)
			}
			n := 0
			for _, row := range rows {
				if row.Batch == batch.ID && row.State == domain.Succeeded {
					n++
				}
			}
			if n == 2 {
				break
			}
			if time.Now().After(end) {
				t.Fatal("batch did not finish")
			}
			time.Sleep(10 * time.Millisecond)
		}
		var events []domain.JobEvent
		if err := json.Unmarshal(w.request(t, "GET", "remote/jobs/events", nil, 200), &events); err != nil || len(events) != 3 {
			t.Fatal("Web completion delivery", err)
		}
		for range 2 {
			w.request(t, "POST", "remote/jobs/events/"+job.ID+"/ack", map[string]any{}, 200)
		}
		if err := json.Unmarshal(w.request(t, "GET", "remote/jobs/events", nil, 200), &events); err != nil || len(events) != 2 {
			t.Fatal("Web acknowledgement", err)
		}
		edit := map[string]any{"path": "doc", "expected_version": initial.Version, "content": "first draft"}
		w.request(t, "PUT", endpoint, edit, 403)
		w.request(t, "PUT", admin+"workspaces/docs/edit-grants", map[string]any{"user": "operator", "allow": true}, 200)
		// 两个已打开同一快照的 Web 请求同时发布不同内容。
		start := make(chan struct{})
		type saveResult struct {
			status int
			draft  string
			err    error
		}
		results := make(chan saveResult, 2)
		for _, draft := range []string{"first draft", "second draft"} {
			go func() {
				<-start
				payload, err := json.Marshal(map[string]string{"path": "doc", "expected_version": initial.Version, "content": draft})
				if err != nil {
					results <- saveResult{err: err}
					return
				}
				req, err := http.NewRequest("PUT", w.url+"/api/fkteams/"+endpoint, bytes.NewReader(payload))
				if err != nil {
					results <- saveResult{err: err}
					return
				}
				req.Header.Set("Content-Type", "application/json")
				resp, err := w.client.Do(req)
				if err != nil {
					results <- saveResult{err: err}
					return
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				results <- saveResult{status: resp.StatusCode, draft: draft}
			}()
		}
		close(start)
		winner, loser := <-results, <-results
		if winner.status != 200 {
			winner, loser = loser, winner
		}
		if winner.err != nil || loser.err != nil || winner.status != 200 || loser.status != 409 {
			t.Fatal("competing saves", winner, loser)
		}
		edit["path"] = "../outside"
		w.request(t, "PUT", endpoint, edit, 400)
		edit["path"] = "link/note"
		w.request(t, "PUT", endpoint, edit, 502)
		edit["path"] = "doc"
		grant["allow"] = false
		w.request(t, "PUT", admin+"workspaces/docs/grants", grant, 200)
		grant["allow"] = true
		w.request(t, "PUT", admin+"workspaces/docs/grants", grant, 200)
		w.request(t, "PUT", endpoint, edit, 403)
		current, err := os.ReadFile(filepath.Join(root, "doc"))
		if err != nil || string(current) != winner.draft {
			t.Fatal("stale writer changed file", err)
		}
		if err := os.WriteFile(filepath.Join(root, "doc"), []byte("published"), 0600); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("browser download follows an owner-bound two-bastion route", func(t *testing.T) {
		w := startProbeWeb(t)
		w.request(t, "POST", "login", map[string]any{"username": "operator", "password": w.password, "cookie_only": true}, 200)
		middle := startProbeHost(t, "middle", identity, []string{target.Address}, nil)
		entry := startProbeHost(t, "entry", identity, []string{middle.node.Address}, nil)
		const admin = "remote/admin/"
		for _, n := range []domain.RouteNodeFacts{entry.node, middle.node, {ID: "end", Address: target.Address, Username: target.Profile.Username, HostKey: target.Profile.HostKey, Identity: target.Profile.Identity}} {
			w.request(t, "POST", admin+"hosts", domain.Host{ID: n.ID, Address: n.Address}, 200)
			w.request(t, "PUT", admin+"hosts/"+n.ID+"/profile", domain.ReadProfile{Username: n.Username, Identity: n.Identity, HostKey: n.HostKey}, 200)
		}
		w.request(t, "POST", admin+"workspaces", domain.Workspace{ID: "docs", HostID: "end", Root: root}, 200)
		w.request(t, "PUT", admin+"routes/r", map[string]any{"max_jumps": 2, "prefix": []string{"entry", "middle"}, "targets": []string{"end"}}, 200)
		download := func(want int) {
			t.Helper()
			res, err := w.client.Get(w.url + "/api/fkteams/remote/workspaces/docs/file?path=doc")
			if err != nil {
				t.Fatal(err)
			}
			defer res.Body.Close()
			if res.StatusCode != want {
				t.Fatal("unexpected response", res.StatusCode)
			}
			if want == http.StatusOK {
				data, err := io.ReadAll(res.Body)
				if err != nil || string(data) != "published" {
					t.Fatal("wrong workspace content")
				}
			}
		}
		w.request(t, "PUT", admin+"workspaces/docs/grants", map[string]any{"subject": domain.Principal{Kind: "user", ID: "operator"}, "allow": false}, 200)
		download(403)
		w.request(t, "PUT", admin+"workspaces/docs/grants", map[string]any{"subject": domain.Principal{Kind: "user", ID: "operator"}, "allow": true}, 200)
		download(200)
		if entry.accepts.Load() != 1 || middle.accepts.Load() != 1 {
			t.Fatal("workspace bypassed route")
		}
		w.request(t, "PUT", admin+"hosts/middle/profile", domain.ReadProfile{Username: middle.node.Username, HostKey: entry.node.HostKey, Identity: middle.node.Identity}, 200)
		download(502)
	})
	t.Run("authorized agent reads through real SFTP", func(t *testing.T) {
		db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "catalog.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		catalog := appremote.NewCatalog(db, reader)
		if err := catalog.CreateHost(ctx, domain.Host{ID: "target", Address: target.Address}); err != nil {
			t.Fatal(err)
		}
		if err := catalog.CreateWorkspace(ctx, domain.Workspace{ID: "docs", HostID: "target", Root: root}); err != nil {
			t.Fatal(err)
		}
		if err := catalog.CreateAgentCredential(ctx, "signer", target.Profile.Identity); err != nil {
			t.Fatal(err)
		}
		bound := domain.ReadProfile{Username: target.Profile.Username, HostKey: target.Profile.HostKey, CredentialID: "signer"}
		if err := catalog.SetReadProfile(ctx, "target", bound); err != nil {
			t.Fatal(err)
		}
		user := domain.Principal{Kind: "user", ID: "operator"}
		if err := catalog.SetReadGrant(ctx, "docs", user, true); err != nil {
			t.Fatal(err)
		}
		enabled := true
		runCtx := appremote.WithDirectAccess(ctx, catalog, user.ID, "remote", func() bool { return enabled })
		tools, err := remotefiles.GetTools("remote", t.TempDir(), nil)
		if err != nil {
			t.Fatal(err)
		}
		invoke := func(callCtx context.Context, want bool) {
			t.Helper()
			result, err := tools[1].Invoke(callCtx, rt.ToolInvocation{Name: "remote_file", Arguments: `{"read":{"workspace_id":"docs","path":"doc"}}`})
			if err != nil {
				t.Fatal(err)
			}
			var out struct {
				Text         string
				ErrorMessage string `json:"error_message"`
			}
			if err := json.Unmarshal([]byte(result.Content), &out); err != nil {
				t.Fatal(err)
			}
			if want && (out.Text != "published" || out.ErrorMessage != "") || !want && (out.Text != "" || out.ErrorMessage == "") {
				t.Fatal("unexpected tool permission result")
			}
		}
		invoke(runCtx, false)
		agentUser := domain.Principal{Kind: "agent", ID: "remote"}
		if err := catalog.SetReadGrant(ctx, "docs", agentUser, true); err != nil {
			t.Fatal(err)
		}
		invoke(runCtx, true)
		middle := startProbeHost(t, "middle", identity, []string{target.Address}, nil)
		entry := startProbeHost(t, "entry", identity, []string{middle.node.Address}, nil)
		for _, n := range []domain.RouteNodeFacts{entry.node, middle.node} {
			if err := catalog.CreateHost(ctx, domain.Host{ID: n.ID, Address: n.Address}); err != nil {
				t.Fatal(err)
			}
			if err := catalog.SetReadProfile(ctx, n.ID, domain.ReadProfile{Username: n.Username, HostKey: n.HostKey, Identity: n.Identity}); err != nil {
				t.Fatal(err)
			}
		}
		if err := catalog.SaveRoute(ctx, domain.Route{ID: "bound", Prefix: []string{"entry", "middle"}, Targets: []string{"target"}, MaxJumps: 2}); err != nil {
			t.Fatal(err)
		}
		invoke(runCtx, false)
		if entry.accepts.Load() != 0 {
			t.Fatal("dialed before consent")
		}
		invoke(ask.WithRuntimeHandler(runCtx, func(_ context.Context, r ask.RuntimeRequest) (*ask.AskResponse, error) {
			return &ask.AskResponse{AskID: "obsolete", Selected: []string{r.Info.Options[1]}}, nil
		}), false)
		invoke(ask.WithRuntimeHandler(runCtx, func(_ context.Context, r ask.RuntimeRequest) (*ask.AskResponse, error) {
			return &ask.AskResponse{AskID: r.ID, Selected: []string{r.Info.Options[1]}}, nil
		}), true)
		if entry.accepts.Load() != 1 || middle.accepts.Load() != 1 {
			t.Fatal("approved read failed to follow bound route")
		}
		invoke(runCtx, false)
		r, err := db.Route(ctx, "bound")
		if err != nil {
			t.Fatal(err)
		}
		if err := catalog.DeleteRoute(ctx, r.ID, r.Revision); err != nil {
			t.Fatal(err)
		}
		invoke(ctx, false)
		invoke(appremote.WithDirectAccess(ctx, catalog, user.ID, "coder", func() bool { return true }), false)
		enabled = false
		invoke(runCtx, false)
		enabled = true
		// 换成经本地 CA 签署的用户证书，先验证未加载时不会退回旧密钥。
		certKey, certSigner := testReadIdentity(t)
		cert := &gossh.Certificate{Key: certSigner.PublicKey(), CertType: gossh.UserCert, ValidPrincipals: []string{"reader"}, ValidBefore: gossh.CertTimeInfinity}
		if err := cert.SignCert(rand.Reader, ca); err != nil {
			t.Fatal(err)
		}
		fp := gossh.FingerprintSHA256(cert)
		if err := catalog.RotateAgentCredential(ctx, "signer", fp, 1); err != nil {
			t.Fatal(err)
		}
		status, err := catalog.InspectAgentCredential(ctx, "signer")
		if err != nil || status.Loaded || status.Version != 2 {
			t.Fatalf("unexpected absent identity status: %v %v", status, err)
		}
		invoke(runCtx, false)
		if err := ring.Add(agent.AddedKey{PrivateKey: certKey, Certificate: cert}); err != nil {
			t.Fatal(err)
		}
		status, err = catalog.InspectAgentCredential(ctx, "signer")
		if err != nil || !status.Loaded || status.Algorithm != cert.Type() {
			t.Fatalf("certificate identity not loaded: %v %v", status, err)
		}
		invoke(runCtx, true)
		if err := catalog.SetReadGrant(ctx, "docs", agentUser, false); err != nil {
			t.Fatal(err)
		}
		invoke(runCtx, false)
	})
	for _, name := range []string{"../doc", "link/file"} {
		if _, err := reader.ReadFile(ctx, target, name); err == nil {
			t.Fatalf("accepted %q", name)
		}
	}
	target.Profile.HostKey = target.Profile.Identity
	if _, err := reader.ReadFile(ctx, target, "doc"); err == nil {
		t.Fatal("accepted changed host key")
	}
	target.Profile.HostKey = gossh.FingerprintSHA256(host.PublicKey())
	target.Profile.Identity = target.Profile.HostKey
	if _, err := reader.ReadFile(ctx, target, "doc"); err == nil {
		t.Fatal("selected unconfigured SSH identity")
	}
}
