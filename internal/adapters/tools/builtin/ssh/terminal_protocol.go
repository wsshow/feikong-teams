package ssh

import (
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"errors"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	d "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
)

//go:embed terminal_bash.sh
var bashIntegration string

func quoteTerminalArgument(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }

// 由远端登录 Shell 启动 Bash，在同一进程内读入用户配置和本次提示符集成。
func terminalLaunch(nonce string) string {
	script := strings.ReplaceAll(bashIntegration, "__NONCE__", nonce)
	launch := "exec bash --rcfile <(printf '%s' \"$1\") -i"
	fallback := "if command -v bash >/dev/null 2>&1; then exec bash -c " + quoteTerminalArgument(launch) + " bash " + quoteTerminalArgument(script) + "; fi; exec \"${SHELL:-/bin/sh}\" -i"
	return "sh -c " + quoteTerminalArgument(fallback)
}

type terminalCall struct {
	armed        chan bool
	done         chan struct{}
	output       bytes.Buffer
	capture, cut bool
	code         int
	interrupted  bool
	activity     *commandActivity
}

// 解析本次会话专属的 OSC 标记，普通输出按原始字节送往 xterm。
type terminalProtocol struct {
	mu         sync.Mutex
	keys       sync.Mutex
	ready      atomic.Bool
	integrated atomic.Bool
	sink       io.Writer
	prefix     []byte
	carry      []byte
	call       *terminalCall
}

func newTerminalProtocol(out io.Writer) (*terminalProtocol, string) {
	nonce := rand.Text()
	return &terminalProtocol{sink: out, prefix: []byte("\x1b]777;fk-" + nonce + ":")}, nonce
}

func (p *terminalProtocol) plain(data []byte) {
	if call := p.call; call != nil && call.capture {
		if call.activity != nil {
			_, _ = call.activity.Write(data)
		}
		n := min(len(data), (64<<10)-call.output.Len())
		call.output.Write(data[:n])
		call.cut = call.cut || n < len(data)
	}
	_, _ = p.sink.Write(data)
}

func (p *terminalProtocol) Write(data []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := len(data)
	if len(p.carry) > 0 {
		data = append(p.carry, data...)
		p.carry = nil
	}
	for len(data) > 0 {
		idx := bytes.Index(data, p.prefix)
		if idx < 0 {
			tail := bytes.LastIndexByte(data, 0x1b)
			if tail >= 0 && bytes.HasPrefix(p.prefix, data[tail:]) {
				p.carry = bytes.Clone(data[tail:])
				data = data[:tail]
			}
			p.plain(data)
			break
		}
		p.plain(data[:idx])
		rest := data[idx+len(p.prefix):]
		end := bytes.IndexByte(rest, 7)
		if end < 0 && len(rest) < 32 {
			p.carry = bytes.Clone(data[idx:])
			break
		}
		if end < 0 || end > 32 {
			p.plain(p.prefix)
			data = rest
			continue
		}
		p.marker(string(rest[:end]))
		data = rest[end+1:]
	}
	return n, nil
}
func (p *terminalProtocol) marker(mark string) {
	call := p.call
	switch mark {
	case "running":
		p.ready.Store(false)
	case "ready":
		if call != nil && call.capture {
			if call.activity != nil {
				call.activity.finish(nil)
			}
			call.interrupted = true
			p.call = nil
			close(call.done)
		}
		p.integrated.Store(true)
		p.ready.Store(true)
	case "accept", "busy":
		if call != nil {
			select {
			case call.armed <- mark == "accept":
			default:
			}
		}
	case "begin":
		if call != nil {
			call.capture = true
		}
	default:
		if call != nil && call.capture && strings.HasPrefix(mark, "end-") {
			code, err := strconv.Atoi(strings.TrimPrefix(mark, "end-"))
			if err == nil && code >= 0 && code < 256 {
				p.ready.Store(true)
				if call.activity != nil {
					call.activity.finish(&code)
				}
				call.code = code
				call.capture = false
				p.call = nil
				close(call.done)
			}
		}
	}
	_, _ = p.sink.Write(nil)
}

func (s *terminalShell) Ready() bool      { return s.protocol.ready.Load() }
func (s *terminalShell) Integrated() bool { return s.protocol.integrated.Load() }

func (s *terminalShell) Write(data []byte) (int, error) {
	p := s.protocol
	p.keys.Lock()
	defer p.keys.Unlock()
	p.ready.Store(false)
	return s.stdin.Write(data)
}

// RunManaged 在当前 Readline 空提示符执行已通过策略的参数列表。
func (s *terminalShell) RunManaged(ctx context.Context, workspace d.Workspace, command d.ManagedCommand) (*d.CommandResult, error) {
	line := command.Line()
	if line == "" || isDangerous(line) || strings.ContainsAny(line, "\n\r\x1b") {
		return nil, port.ErrDenied
	}
	p := s.protocol
	call := &terminalCall{armed: make(chan bool, 1), done: make(chan struct{})}
	p.mu.Lock()
	if p.call != nil || !p.ready.Swap(false) {
		p.mu.Unlock()
		return nil, port.ErrTerminalBusy
	}
	p.call = call
	p.mu.Unlock()
	dispatched := false
	defer func() {
		if !dispatched {
			p.mu.Lock()
			if p.call == call {
				if call.activity != nil {
					call.activity.finish(nil)
				}
				p.call = nil
			}
			p.mu.Unlock()
		}
	}()
	// 握手期间串行化按键，防止交还控制时把管理员输入当成助手命令。
	p.keys.Lock()
	err := func() error {
		defer p.keys.Unlock()
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := io.WriteString(s.stdin, "\x1b[91;7~"); err != nil {
			return err
		}
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return port.ErrTerminalBusy
		case allowed := <-call.armed:
			if !allowed {
				return port.ErrTerminalBusy
			}
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		p.mu.Lock()
		call.activity = s.files.monitor.begin(workspace, line)
		p.mu.Unlock()
		_, err := io.WriteString(s.stdin, "\x1b[200~"+line+"\x1b[201~\x1b[92;7~")
		return err
	}()
	if err != nil {
		return nil, err
	}
	dispatched = true
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-s.closed:
		return nil, errors.New("terminal closed")
	case <-call.done:
		if call.interrupted {
			return nil, errors.New("terminal command interrupted")
		}
		page := s.files.outputs.capture(workspace, bytes.ReplaceAll(call.output.Bytes(), []byte("\r\n"), []byte("\n")), call.cut)
		return &d.CommandResult{OutputContinuation: page.OutputContinuation, Output: page.Output, Truncated: call.cut || page.NextPage != nil, ExitCode: call.code}, nil
	}
}
