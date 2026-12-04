package ssh

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net"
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
}
