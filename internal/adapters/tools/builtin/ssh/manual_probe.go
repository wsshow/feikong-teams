package ssh

import (
	"context"
	"errors"
	port "fkteams/internal/ports/remote"
	"net"
	"sync/atomic"
	"time"

	domain "fkteams/internal/domain/remote"
	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// ManualProbe 为一次管理员请求建立并验证 SSH 路线，所有连接都在返回前释放。
type ManualProbe struct{ hopTimeout time.Duration }

type probeRoot struct {
	conn        net.Conn
	interrupted atomic.Bool
}

type probeLink struct {
	raw    net.Conn
	root   *probeRoot
	client *gossh.Client
}

// 首先取消本跳；只有对端一直不完成关闭时才中止最外层套接字。
func (l probeLink) interruptOn(ctx context.Context) func() {
	finished := make(chan struct{})
	drained := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(drained)
		fallback := time.AfterFunc(250*time.Millisecond, func() { l.root.interrupted.Store(true); _ = l.root.conn.Close() })
		_ = l.raw.Close()
		<-finished
		fallback.Stop()
	})
	return func() {
		close(finished)
		if !stop() {
			<-drained
		}
	}
}

// Check 验证已登记的节点并返回各节点的最终状态。
func (p ManualProbe) Check(ctx context.Context, nodes []domain.RouteNodeFacts, prefix int, logins map[string]port.ProbeLogin) domain.ProbeResult {
	steps := make([]domain.ProbeStep, len(nodes))
	for i, n := range nodes {
		steps[i] = domain.ProbeStep{ID: n.ID, Status: "skipped"}
	}
	result := domain.ProbeResult{Prefix: steps[:prefix], Targets: steps[prefix:]}
	links := make([]probeLink, len(nodes))
	roots := make([]*probeRoot, 0, 2)
	defer func() {
		for _, root := range roots {
			_ = root.conn.Close()
		}
		for _, l := range links {
			if l.client != nil {
				_ = l.client.Close()
			}
		}
	}()
	timeout := p.hopTimeout
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	for i, n := range nodes {
		parent := min(i, prefix) - 1
		var upstream probeLink
		if parent >= 0 {
			upstream = links[parent]
			if upstream.root.interrupted.Load() {
				break
			}
		}
		hop, done := context.WithTimeout(ctx, timeout)
		l, status := authenticateProbeHop(hop, n, upstream, logins[n.ID])
		done()
		links[i] = l
		if l.client != nil && parent < 0 {
			roots = append(roots, l.root)
			stop := context.AfterFunc(ctx, func() { _ = l.root.conn.Close() })
			defer stop()
		}
		steps[i].Status = status
		if ctx.Err() != nil || (i < prefix && status != "verified") {
			break
		}
	}
	for i, l := range links {
		if l.client == nil || l.root.interrupted.Load() || ctx.Err() != nil {
			continue
		}
		health, done := context.WithTimeout(ctx, 3*time.Second)
		stop := l.interruptOn(health)
		_, _, err := l.client.SendRequest("keepalive@openssh.com", true, nil)
		stop()
		expired := health.Err() != nil
		done()
		if err != nil {
			steps[i].Status = "disconnected"
			if expired {
				steps[i].Status = "timeout"
			}
			if i < prefix {
				for j := i + 1; j < len(steps); j++ {
					if links[j].client != nil {
						if expired {
							steps[j].Status = "unconfirmed"
						} else {
							steps[j].Status = "invalidated"
						}
					}
				}
				break
			}
		}
	}
	return result
}

func authenticateProbeHop(ctx context.Context, n domain.RouteNodeFacts, upstream probeLink, login port.ProbeLogin) (probeLink, string) {
	if login.Kind != "" {
		return connectProbeHop(ctx, n, upstream, managedAuth(login))
	}
	// 枚举与签名共用本跳的截止时间，等待硬件确认的 Agent 也能被取消。
	sock, closeAgent, err := openReadAgent(ctx)
	if err == nil {
		defer closeAgent()
		identities, _ := agent.NewClient(sock).Signers()
		for _, s := range identities {
			if gossh.FingerprintSHA256(s.PublicKey()) == n.Identity {
				return connectProbeHop(ctx, n, upstream, gossh.PublicKeys(s))
			}
		}
	}
	if ctx.Err() != nil {
		return probeLink{}, "timeout"
	}
	return probeLink{}, "identity_unavailable"
}

func connectProbeHop(ctx context.Context, n domain.RouteNodeFacts, upstream probeLink, auth gossh.AuthMethod) (probeLink, string) {
	if auth == nil {
		return probeLink{}, "identity_unavailable"
	}
	var l probeLink
	var err error
	if upstream.client == nil {
		var dialer net.Dialer
		l.raw, err = dialer.DialContext(ctx, "tcp", n.Address)
		l.root = &probeRoot{conn: l.raw}
	} else {
		l.root = upstream.root
		l.raw, err = upstream.client.DialContext(ctx, "tcp", n.Address)
	}
	if err != nil {
		if ctx.Err() != nil {
			return probeLink{}, "timeout"
		}
		return probeLink{}, "unreachable"
	}
	stop := l.interruptOn(ctx)
	var changed atomic.Bool
	cfg := gossh.ClientConfig{User: n.Username, HostKeyAlgorithms: probeHostAlgorithms(n.HostAlgorithm), Auth: []gossh.AuthMethod{auth}, HostKeyCallback: func(_ string, _ net.Addr, k gossh.PublicKey) error {
		if gossh.FingerprintSHA256(k) != n.HostKey {
			changed.Store(true)
			return errors.New("host key mismatch")
		}
		return nil
	}}
	conn, ch, req, err := gossh.NewClientConn(l.raw, n.Address, &cfg)
	stop()
	if ctx.Err() != nil {
		_ = l.raw.Close()
		return probeLink{}, "timeout"
	}
	if err != nil {
		_ = l.raw.Close()
		if changed.Load() {
			return probeLink{}, "host_key_changed"
		}
		return probeLink{}, "authentication_failed"
	}
	l.client = gossh.NewClient(conn, ch, req)
	return l, "verified"
}

// ValidateLogin 在加密保存前验证认证材料的类型及私钥口令。
func (ManualProbe) ValidateLogin(login port.ProbeLogin) bool { return managedAuth(login) != nil }
func managedAuth(login port.ProbeLogin) gossh.AuthMethod {
	switch login.Kind {
	case "password":
		if len(login.Secret) > 0 && len(login.Passphrase) == 0 {
			return gossh.PasswordCallback(func() (string, error) { return string(login.Secret), nil })
		}
	case "private_key":
		var signer gossh.Signer
		var err error
		if len(login.Passphrase) > 0 {
			signer, err = gossh.ParsePrivateKeyWithPassphrase(login.Secret, login.Passphrase)
		} else {
			signer, err = gossh.ParsePrivateKey(login.Secret)
		}
		if err == nil {
			return gossh.PublicKeys(signer)
		}
	}
	return nil
}

func probeHostAlgorithms(family string) []string {
	switch family {
	case "ed25519":
		return []string{gossh.KeyAlgoED25519}
	case "rsa":
		return []string{gossh.KeyAlgoRSASHA512, gossh.KeyAlgoRSASHA256}
	case "ecdsa":
		return []string{gossh.KeyAlgoECDSA256, gossh.KeyAlgoECDSA384, gossh.KeyAlgoECDSA521}
	default:
		supported := gossh.SupportedAlgorithms().HostKeys
		preferred := []string{gossh.KeyAlgoED25519}
		for _, name := range supported {
			if name != gossh.KeyAlgoED25519 {
				preferred = append(preferred, name)
			}
		}
		return preferred
	}
}
