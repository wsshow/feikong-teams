package ssh

import (
	"context"
	"crypto/rand"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	domain "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

type waitingSigner struct {
	agent.Agent
	entered chan struct{}
	release chan struct{}
}

func (s *waitingSigner) Sign(gossh.PublicKey, []byte) (*gossh.Signature, error) {
	close(s.entered)
	<-s.release
	return nil, errors.New("confirmation abandoned")
}

func TestProbeAgentWaitingForConfirmationHonorsHopDeadline(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix agent")
	}
	priv, signer := testReadIdentity(t)
	pw := rand.Text()
	host := startProbeHost(t, "target", signer, nil, nil, pw)
	dir, err := os.MkdirTemp("", "fkagent")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	socket, err := net.Listen("unix", filepath.Join(dir, "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	t.Setenv("SSH_AUTH_SOCK", socket.Addr().String())
	ring := agent.NewKeyring()
	if err := ring.Add(agent.AddedKey{PrivateKey: priv}); err != nil {
		t.Fatal(err)
	}
	waiter := &waitingSigner{Agent: ring, entered: make(chan struct{}), release: make(chan struct{})}
	defer close(waiter.release)
	go func() {
		c, err := socket.Accept()
		if err == nil {
			defer c.Close()
			_ = agent.ServeAgent(waiter, c)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	probe := ManualProbe{hopTimeout: 500 * time.Millisecond}
	nodes := []domain.RouteNodeFacts{host.node}
	finished := make(chan domain.ProbeResult, 1)
	go func() { finished <- probe.Check(ctx, nodes, 0, nil) }()
	select {
	case <-waiter.entered:
	case <-ctx.Done():
		t.Fatal("signing did not begin")
	}
	select {
	case r := <-finished:
		if r.Targets[0].Status != "timeout" || ctx.Err() != nil {
			t.Fatal(r)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("signer held the probe beyond the hop deadline")
	}
	result := probe.Check(ctx, nodes, 0, map[string]port.ProbeLogin{host.node.ID: {Kind: "password", Secret: []byte(pw)}})
	if result.Targets[0].Status != "verified" {
		t.Fatal(result)
	}
}
