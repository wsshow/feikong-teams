package ssh

import (
	"context"
	"errors"
	port "fkteams/internal/ports/remote"
	"net"
	"os"
	"sync/atomic"
	"time"

	domain "fkteams/internal/domain/remote"
	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"
)

// ManualProbe 负责服务端的 SSH 身份验证、路线检查和交互文件连接。
type ManualProbe struct {
	hopTimeout time.Duration
	pool       *probePrefixes
}

type probeRoot struct {
	conn        net.Conn
	interrupted atomic.Bool
}

type probeLink struct {
	raw             net.Conn
	root            *probeRoot
	client          *gossh.Client
	offeredHostKey  string
	verifiedHostKey string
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

func (l probeLink) close() {
	timer := time.AfterFunc(250*time.Millisecond, func() { l.root.interrupted.Store(true); _ = l.root.conn.Close() })
	_ = l.raw.Close()
	timer.Stop()
}

// Check 验证已登记的节点并返回各节点的最终状态。
func (p ManualProbe) Check(ctx context.Context, nodes []domain.RouteNodeFacts, prefix int, logins map[string]port.ProbeLogin) domain.ProbeResult {
	return p.CheckSession(ctx, "", nodes, prefix, logins)
}

// CheckSession 仅对当前管理员会话复用跳板，每个目标均独立认证。
func (p ManualProbe) CheckSession(ctx context.Context, scope string, nodes []domain.RouteNodeFacts, prefix int, logins map[string]port.ProbeLogin) domain.ProbeResult {
	steps := make([]domain.ProbeStep, len(nodes))
	for i, n := range nodes {
		steps[i] = domain.ProbeStep{ID: n.ID, Status: "skipped"}
	}
	result := domain.ProbeResult{Prefix: steps[:prefix], Targets: steps[prefix:]}
	links := make([]probeLink, len(nodes))
	shared := scope != "" && p.pool != nil
	var parentEntry *prefixEntry
	roots := make([]*probeRoot, 0, 2)
	defer func() {
		for _, root := range roots {
			_ = root.conn.Close()
		}
		for i, l := range links {
			if shared && i < prefix {
				continue
			}
			if l.client != nil {
				l.close()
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
		var l probeLink
		var status string
		if shared && i < prefix {
			e, link, state, reused := p.pool.acquire(hop, prefixKey{scope: scope, parent: parentEntry, node: n}, logins[n.ID])
			if e != nil {
				defer p.pool.release(e)
			}
			parentEntry, l, status = e, link, state
			steps[i].Reused = reused
		} else {
			l, status = authenticateProbeHop(hop, n, upstream, logins[n.ID])
		}
		done()
		links[i] = l
		if l.client != nil && parent < 0 && !(shared && i < prefix) {
			roots = append(roots, l.root)
			stop := context.AfterFunc(ctx, func() { _ = l.root.conn.Close() })
			defer stop()
		}
		steps[i].Status = status
		steps[i].OfferedHostKey = l.offeredHostKey
		if ctx.Err() != nil || (i < prefix && status != "verified") {
			break
		}
	}
	for i, l := range links {
		if l.client == nil || l.root.interrupted.Load() || ctx.Err() != nil {
			continue
		}
		healthParent := ctx
		// 单个请求取消不能打断其他验证正在使用的跳板健康检查。
		if shared && i < prefix {
			healthParent = context.WithoutCancel(ctx)
		}
		health, done := context.WithTimeout(healthParent, 3*time.Second)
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
	if n.HostKey == "" && login.Kind != "password" {
		return probeLink{}, "host_key_required"
	}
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

// 转发请求在尚未收到通道号时无法单独撤销，超时后回收无应答的上游传输。
func dialProbeTarget(ctx context.Context, upstream probeLink, address string) (net.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	type reply struct {
		conn net.Conn
		err  error
	}
	ready := make(chan reply, 1)
	go func() { conn, err := upstream.client.Dial("tcp", address); ready <- reply{conn, err} }()
	select {
	case r := <-ready:
		return r.conn, r.err
	case <-ctx.Done():
		timer := time.AfterFunc(250*time.Millisecond, func() { upstream.root.interrupted.Store(true); _ = upstream.root.conn.Close() })
		r := <-ready
		if r.conn != nil {
			_ = r.conn.Close()
		}
		timer.Stop()
		return nil, ctx.Err()
	}
}

func connectProbeHop(ctx context.Context, n domain.RouteNodeFacts, upstream probeLink, auth gossh.AuthMethod) (probeLink, string) {
	if auth == nil {
		return probeLink{}, "identity_unavailable"
	}
	var l probeLink
	var err error
	var knownHosts gossh.HostKeyCallback
	if n.HostKey == "" {
		knownHosts, err = loadHostKeyCallback("")
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return probeLink{}, "host_trust_unavailable"
		}
	}
	if upstream.client == nil {
		var dialer net.Dialer
		l.raw, err = dialer.DialContext(ctx, "tcp", n.Address)
		l.root = &probeRoot{conn: l.raw}
	} else {
		l.root = upstream.root
		l.raw, err = dialProbeTarget(ctx, upstream, n.Address)
	}
	if err != nil {
		if ctx.Err() != nil {
			return probeLink{}, "timeout"
		}
		return probeLink{}, "unreachable"
	}
	stop := l.interruptOn(ctx)
	var changed atomic.Bool
	var offered atomic.Pointer[string]
	var presented atomic.Pointer[string]
	cfg := gossh.ClientConfig{User: n.Username, HostKeyAlgorithms: probeHostAlgorithms(n.HostAlgorithm), Auth: []gossh.AuthMethod{auth}, HostKeyCallback: func(host string, addr net.Addr, k gossh.PublicKey) error {
		fp := gossh.FingerprintSHA256(k)
		presented.Store(&fp)
		if n.HostKey == "" {
			if knownHosts != nil {
				err := knownHosts(host, addr, k)
				if err == nil {
					return nil
				}
				var keyErr *knownhosts.KeyError
				if !errors.As(err, &keyErr) || len(keyErr.Want) > 0 {
					changed.Store(true)
					return err
				}
			}
			offered.Store(&fp)
			return errors.New("unconfirmed host key")
		}
		if fp != n.HostKey {
			changed.Store(true)
			return errors.New("host key mismatch")
		}
		return nil
	}}
	conn, ch, req, err := gossh.NewClientConn(l.raw, n.Address, &cfg)
	clear(cfg.Auth)
	stop()
	if ctx.Err() != nil {
		_ = l.raw.Close()
		return probeLink{}, "timeout"
	}
	if err != nil {
		_ = l.raw.Close()
		if fp := offered.Load(); fp != nil {
			return probeLink{offeredHostKey: *fp}, "host_key_required"
		}
		if changed.Load() {
			return probeLink{}, "host_key_changed"
		}
		return probeLink{}, "authentication_failed"
	}
	verified := presented.Load()
	if verified == nil {
		_ = conn.Close()
		return probeLink{}, "host_key_required"
	}
	l.verifiedHostKey = *verified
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

// OfferedFingerprint 在 SSH 认证前终止握手，获取对端实际出示的主机公钥。
func (ManualProbe) OfferedFingerprint(ctx context.Context, n domain.RouteNodeFacts) (string, error) {
	var dial net.Dialer
	raw, err := dial.DialContext(ctx, "tcp", n.Address)
	if err != nil {
		return "", err
	}
	defer raw.Close()
	stop := context.AfterFunc(ctx, func() { _ = raw.Close() })
	defer stop()
	var fingerprint string
	observed := errors.New("host key observed")
	config := gossh.ClientConfig{HostKeyAlgorithms: probeHostAlgorithms(n.HostAlgorithm), HostKeyCallback: func(_ string, _ net.Addr, key gossh.PublicKey) error {
		fingerprint = gossh.FingerprintSHA256(key)
		return observed
	}}
	conn, _, _, err := gossh.NewClientConn(raw, n.Address, &config)
	if conn != nil {
		_ = conn.Close()
	}
	if fingerprint != "" && ctx.Err() == nil {
		return fingerprint, nil
	}
	return "", errors.Join(err, ctx.Err())
}
