package ssh

import (
	"context"
	"crypto/rand"
	"net"
	"testing"
	"time"

	domain "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
)

func TestTargetTimeoutKeepsVerifiedSiblingsAndPrefix(t *testing.T) {
	sleeper, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer sleeper.Close()
	// 接受 TCP 后始终不发送 SSH 版本行，模拟单一目标握手超时。
	done := make(chan struct{})
	defer close(done)
	go func() {
		c, err := sleeper.Accept()
		if err == nil {
			defer c.Close()
			<-done
		}
	}()
	pw := rand.Text()
	_, signer := testReadIdentity(t)
	a := startProbeHost(t, "healthy", signer, nil, nil, pw)
	slow := a.node
	slow.ID = "slow"
	slow.Address = sleeper.Addr().String()
	jump := startProbeHost(t, "jump", signer, []string{a.node.Address, slow.Address}, nil, pw)
	nodes := []domain.RouteNodeFacts{jump.node, a.node, slow}
	logins := map[string]port.ProbeLogin{}
	for _, n := range nodes {
		logins[n.ID] = port.ProbeLogin{Kind: "password", Secret: []byte(pw)}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	result := (ManualProbe{hopTimeout: 400 * time.Millisecond}).Check(ctx, nodes, 1, logins)
	if ctx.Err() != nil || result.Prefix[0].Status != "verified" || result.Targets[0].Status != "verified" || result.Targets[1].Status != "timeout" {
		t.Fatal(result)
	}
}
