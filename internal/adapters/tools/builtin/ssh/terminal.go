package ssh

import (
	"context"
	"io"

	port "fkteams/internal/ports/remote"
	gossh "golang.org/x/crypto/ssh"
)

type terminalShell struct {
	*gossh.Session
	stdin    io.Writer
	protocol *terminalProtocol
	closed   chan struct{}
	files    *browserFiles
}

func (s *terminalShell) Wait() error {
	err := s.Session.Wait()
	p := s.protocol
	p.mu.Lock()
	if call := p.call; call != nil && call.activity != nil {
		call.activity.finish(nil)
	}
	if len(p.carry) > 0 {
		p.plain(p.carry)
		p.carry = nil
	}
	p.ready.Store(false)
	close(s.closed)
	p.mu.Unlock()
	return err
}

func (s *terminalShell) Resize(cols, rows int) error { return s.WindowChange(rows, cols) }

func (s *browserFiles) OpenShell(ctx context.Context, output io.Writer, cols, rows int) (port.Shell, string, error) {
	stop := s.interruptOn(ctx)
	defer stop()
	session, err := s.link.client.NewSession()
	if err != nil {
		return nil, "", err
	}
	protocol, nonce := newTerminalProtocol(output)
	session.Stdout, session.Stderr = protocol, protocol
	input, err := session.StdinPipe()
	if err == nil {
		err = session.RequestPty("xterm-256color", rows, cols, gossh.TerminalModes{})
	}
	if err == nil {
		err = session.Start(terminalLaunch(nonce))
	}
	if err != nil {
		_ = session.Close()
		return nil, "", err
	}
	return &terminalShell{Session: session, stdin: input, protocol: protocol, closed: make(chan struct{}), files: s}, s.link.client.User(), nil
}
