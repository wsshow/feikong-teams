package ssh

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fkteams/internal/adapters/storage/sqlite"
	appremote "fkteams/internal/app/remote"
	port "fkteams/internal/ports/remote"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	domain "fkteams/internal/domain/remote"
	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

type testProbeHost struct {
	node             domain.RouteNodeFacts
	accepts          atomic.Int32
	passwordAttempts atomic.Int32
}

func startProbeHost(t *testing.T, id string, identity gossh.Signer, allowed []string, drop *atomic.Bool, password ...string) *testProbeHost {
	t.Helper()
	return startMappedProbeHost(t, id, identity, allowed, drop, nil, password...)
}

func startMappedProbeHost(t *testing.T, id string, identity gossh.Signer, allowed []string, drop *atomic.Bool, aliases map[string]string, password ...string) *testProbeHost {
	t.Helper()
	_, host := testReadIdentity(t)
	h := &testProbeHost{}
	cfg := &gossh.ServerConfig{PublicKeyCallback: func(m gossh.ConnMetadata, k gossh.PublicKey) (*gossh.Permissions, error) {
		if m.User() != "probe" || !bytes.Equal(k.Marshal(), identity.PublicKey().Marshal()) {
			return nil, os.ErrPermission
		}
		return nil, nil
	}}
	if len(password) > 0 {
		cfg.PasswordCallback = func(m gossh.ConnMetadata, s []byte) (*gossh.Permissions, error) {
			h.passwordAttempts.Add(1)
			if m.User() == "probe" && bytes.Equal(s, []byte(password[0])) {
				return nil, nil
			}
			return nil, os.ErrPermission
		}
	}
	cfg.AddHostKey(host)
	listen, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listen.Close() })
	h.node = domain.RouteNodeFacts{ID: id, Username: "probe", Address: listen.Addr().String(), HostKey: gossh.FingerprintSHA256(host.PublicKey()), Identity: gossh.FingerprintSHA256(identity.PublicKey())}
	go func() {
		for {
			raw, err := listen.Accept()
			if err != nil {
				return
			}
			h.accepts.Add(1)
			go func() {
				defer raw.Close()
				srv, channels, reqs, err := gossh.NewServerConn(raw, cfg)
				if err != nil {
					return
				}
				defer srv.Close()
				go gossh.DiscardRequests(reqs)
				for ch := range channels {
					var req struct {
						Host       string
						Port       uint32
						Origin     string
						OriginPort uint32
					}
					if ch.ChannelType() != "direct-tcpip" || gossh.Unmarshal(ch.ExtraData(), &req) != nil {
						_ = ch.Reject(gossh.Prohibited, "denied")
						continue
					}
					addr := net.JoinHostPort(req.Host, strconv.Itoa(int(req.Port)))
					found := false
					for i, a := range allowed {
						if a == addr {
							found = true
							if i == 1 && drop != nil && drop.Load() {
								return
							}
							break
						}
					}
					if !found {
						_ = ch.Reject(gossh.Prohibited, "denied")
						continue
					}
					if actual := aliases[addr]; actual != "" {
						addr = actual
					}
					dst, err := net.DialTimeout("tcp", addr, time.Second)
					if err != nil {
						_ = ch.Reject(gossh.ConnectionFailed, "unavailable")
						continue
					}
					channel, requests, err := ch.Accept()
					if err != nil {
						_ = dst.Close()
						return
					}
					go gossh.DiscardRequests(requests)
					go func() { defer dst.Close(); _, _ = io.Copy(dst, channel) }()
					go func() { defer channel.Close(); _, _ = io.Copy(channel, dst) }()
				}
			}()
		}
	}()
	return h
}

func TestManualProbeRealRoute(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix agent")
	}
	priv, signer := testReadIdentity(t)
	dir, err := os.MkdirTemp("", "probe")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sock, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer sock.Close()
	t.Setenv("SSH_AUTH_SOCK", sock.Addr().String())
	ring := agent.NewKeyring()
	if err := ring.Add(agent.AddedKey{PrivateKey: priv}); err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			conn, err := sock.Accept()
			if err != nil {
				return
			}
			go func() { defer conn.Close(); _ = agent.ServeAgent(ring, conn) }()
		}
	}()
	a := startProbeHost(t, "a", signer, nil, nil)
	b := startProbeHost(t, "b", signer, nil, nil)
	var drop atomic.Bool
	inner := startProbeHost(t, "inner", signer, []string{a.node.Address, b.node.Address}, &drop)
	outer := startProbeHost(t, "outer", signer, []string{inner.node.Address}, nil)
	nodes := []domain.RouteNodeFacts{outer.node, inner.node, a.node, b.node}
	run := func() domain.ProbeResult {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		return (ManualProbe{}).Check(ctx, nodes, 2, nil)
	}
	res := run()
	for _, step := range append(res.Prefix, res.Targets...) {
		if step.Status != "verified" {
			t.Fatal(step)
		}
	}
	for _, host := range []*testProbeHost{outer, inner, a, b} {
		if host.accepts.Load() != 1 {
			t.Fatal("unexpected handshake count", host.node.ID)
		}
	}
	drop.Store(true)
	res = run()
	if res.Prefix[0].Status != "verified" || res.Prefix[1].Status != "disconnected" || res.Targets[0].Status != "invalidated" || res.Targets[1].Status == "verified" || b.accepts.Load() != 1 {
		t.Fatal(res)
	}
	nodes[1].HostKey = a.node.HostKey
	res = run()
	if res.Prefix[1].Status != "host_key_changed" || res.Targets[0].Status != "skipped" || a.accepts.Load() != 2 {
		t.Fatal(res)
	}
}

// 加密私钥与随机口令仅在本次测试内生成。
func TestManualVaultAuthenticatesAfterRestart(t *testing.T) {
	ctx := context.Background()
	priv, id := testReadIdentity(t)
	server := startProbeHost(t, "target", id, nil, nil)
	phrase := []byte(rand.Text())
	encoded, err := gossh.MarshalPrivateKeyWithPassphrase(priv, "", phrase)
	if err != nil {
		t.Fatal(err)
	}
	login := port.ProbeLogin{Kind: "private_key", Secret: pem.EncodeToMemory(encoded), Passphrase: phrase}
	key := make([]byte, 32)
	rand.Read(key)
	path := filepath.Join(t.TempDir(), "catalog.db")
	db, err := sqlite.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	catalog := appremote.NewCatalog(db, nil)
	probe := appremote.NewManualProbe(catalog, ManualProbe{}, db)
	if err := catalog.CreateHost(ctx, domain.Host{ID: server.node.ID, Address: server.node.Address}); err != nil {
		t.Fatal(err)
	}
	profile := domain.VaultProfile{HostID: server.node.ID, Username: server.node.Username, HostKey: server.node.HostKey, Kind: login.Kind}
	wrong := login
	wrong.Passphrase = []byte(rand.Text())
	if probe.SaveLogin(ctx, profile, wrong, key) == nil {
		t.Fatal("accepted incorrect private key passphrase")
	}
	if err := probe.SaveLogin(ctx, profile, login, key); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range [][]byte{key, phrase, login.Secret, []byte("BEGIN OPENSSH PRIVATE KEY")} {
		if bytes.Contains(body, s) {
			t.Fatal("sensitive material persisted")
		}
	}
	db, err = sqlite.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	catalog = appremote.NewCatalog(db, nil)
	probe = appremote.NewManualProbe(catalog, ManualProbe{}, db)
	verify := func(k []byte) (domain.ProbeResult, error) {
		return probe.Verify(ctx, nil, []string{profile.HostID}, 0, k)
	}
	if _, err := verify(make([]byte, 32)); !errors.Is(err, appremote.ErrVaultKey) || server.accepts.Load() != 0 {
		t.Fatal("unlocked with wrong key")
	}
	res, err := verify(key)
	if err != nil || res.Targets[0].Status != "verified" {
		t.Fatal("private key authentication failed", err)
	}
	inventory, err := catalog.OwnerInventory(ctx)
	if err != nil || len(inventory.VaultProfiles) != 1 {
		t.Fatal("missing vault metadata")
	}
	profile.Revision = inventory.VaultProfiles[0].Revision
	if err := probe.RemoveLogin(ctx, profile.HostID, "stale"); err == nil {
		t.Fatal("stale removal succeeded")
	}
	if err := probe.RemoveLogin(ctx, profile.HostID, profile.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err := verify(key); !errors.Is(err, appremote.ErrRouteInput) {
		t.Fatal("removed credential accepted")
	}
}
