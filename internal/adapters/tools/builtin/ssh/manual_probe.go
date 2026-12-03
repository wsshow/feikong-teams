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
type ManualProbe struct{}

// Check 验证已登记的节点并返回各节点的最终状态。
func (ManualProbe) Check(ctx context.Context, nodes []domain.RouteNodeFacts, prefix int, logins map[string]port.ProbeLogin) domain.ProbeResult {
	steps := make([]domain.ProbeStep, len(nodes))
	for i, n := range nodes {
		steps[i] = domain.ProbeStep{ID: n.ID, Status: "skipped"}
	}
	result := domain.ProbeResult{Prefix: steps[:prefix], Targets: steps[prefix:]}
	identities := map[string]gossh.Signer{}
	if len(logins) < len(nodes) {
		sock, closeAgent, err := openReadAgent(ctx)
		if err == nil {
			defer closeAgent()
			signers, _ := agent.NewClient(sock).Signers()

			for _, s := range signers {
				identities[gossh.FingerprintSHA256(s.PublicKey())] = s
			}
		}
	}
	var err error
	clients := make([]*gossh.Client, len(nodes))
	// 先关闭根套接字，防止下游关闭阻塞；直连的两个目标各自拥有根。
	var roots []net.Conn
	defer func() {
		for _, c := range roots {
			_ = c.Close()
		}
		for _, c := range clients {
			if c != nil {
				_ = c.Close()
			}
		}
	}()
	batch, abort := context.WithCancel(ctx)
	defer abort()
	for i, n := range nodes {
		var auth gossh.AuthMethod
		if login, ok := logins[n.ID]; ok {
			auth = managedAuth(login)
		} else if s := identities[n.Identity]; s != nil {
			auth = gossh.PublicKeys(s)
		}
		if auth == nil {
			steps[i].Status = "identity_unavailable"
			if i < prefix {
				break
			}
			continue
		}
		parent := min(i, prefix) - 1
		hop, done := context.WithTimeout(batch, 8*time.Second)
		// 转发通道没有套接字期限，单跳超时即中止整批并关闭最外层传输。
		stop := context.AfterFunc(hop, abort)
		var raw net.Conn
		if parent < 0 {
			var d net.Dialer
			raw, err = d.DialContext(hop, "tcp", n.Address)
		} else {
			raw, err = clients[parent].DialContext(hop, "tcp", n.Address)
		}
		status := "unreachable"
		if err == nil {
			if parent < 0 {
				roots = append(roots, raw)
				closeRoot := context.AfterFunc(batch, func() { _ = raw.Close() })
				defer closeRoot()
			}
			status = "authentication_failed"
			var changed atomic.Bool
			cfg := gossh.ClientConfig{User: n.Username, HostKeyAlgorithms: probeHostAlgorithms(n.HostAlgorithm), Auth: []gossh.AuthMethod{auth}, HostKeyCallback: func(_ string, _ net.Addr, k gossh.PublicKey) error {
				if gossh.FingerprintSHA256(k) != n.HostKey {
					changed.Store(true)
					return errors.New("host key mismatch")
				}
				return nil
			}}
			conn, ch, req, handshakeErr := gossh.NewClientConn(raw, n.Address, &cfg)
			if handshakeErr == nil {
				clients[i] = gossh.NewClient(conn, ch, req)
				status = "verified"
			} else {
				_ = raw.Close()
				if changed.Load() {
					status = "host_key_changed"
				}
			}
		}
		timedOut := hop.Err() != nil
		stop()
		done()
		if timedOut {
			status = "timeout"
		}
		steps[i].Status = status
		if batch.Err() != nil || (i < prefix && status != "verified") {
			break
		}
	}
	// 再次检查已认证连接。上游失效后它的所有后代都失去本次验证。
	for i, c := range clients {
		if c == nil {
			continue
		}
		timer := time.AfterFunc(3*time.Second, abort)
		_, _, err := c.SendRequest("keepalive@openssh.com", true, nil)
		timer.Stop()
		if err != nil {
			steps[i].Status = "disconnected"
			if i < prefix {
				for j := i + 1; j < len(steps); j++ {
					if clients[j] != nil {
						steps[j].Status = "invalidated"
					}
				}
				break
			}
		}
	}
	return result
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
