package ssh

import (
	"context"
	"errors"
	"net"
	"time"

	domain "fkteams/internal/domain/remote"
	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// ManualProbe 为一次管理员请求建立并验证 SSH 路线，所有连接都在返回前释放。
type ManualProbe struct{}

func (ManualProbe) Check(ctx context.Context, nodes []domain.RouteNodeFacts, prefix int) domain.ProbeResult {
	steps := make([]domain.ProbeStep, len(nodes))
	for i, n := range nodes {
		steps[i] = domain.ProbeStep{ID: n.ID, Status: "skipped"}
	}
	result := domain.ProbeResult{Prefix: steps[:prefix], Targets: steps[prefix:]}
	sock, closeAgent, err := openReadAgent(ctx)
	if err != nil {
		steps[0].Status = "identity_unavailable"
		return result
	}
	defer closeAgent()
	signers, err := agent.NewClient(sock).Signers()
	if err != nil {
		steps[0].Status = "identity_unavailable"
		return result
	}
	identities := map[string]gossh.Signer{}
	for _, s := range signers {
		identities[gossh.FingerprintSHA256(s.PublicKey())] = s
	}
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
		s := identities[n.Identity]
		if s == nil {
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
			cfg := gossh.ClientConfig{User: n.Username, Auth: []gossh.AuthMethod{gossh.PublicKeys(s)}, HostKeyCallback: func(_ string, _ net.Addr, k gossh.PublicKey) error {
				if gossh.FingerprintSHA256(k) != n.HostKey {
					status = "host_key_changed"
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
