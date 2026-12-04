package ssh

import (
	"bytes"
	"testing"
)

func TestTerminalProtocolSeparatesPartialMarkersFromSharedOutput(t *testing.T) {
	var visible bytes.Buffer
	p, _ := newTerminalProtocol(&visible)
	call := &terminalCall{armed: make(chan bool, 1), done: make(chan struct{})}
	p.call = call
	mark := func(value string) string { return string(p.prefix) + value + "\a" }
	input := "before" + mark("accept") + mark("begin") + "output\r\n" + mark("end-7") + mark("ready") + "after"
	for _, b := range []byte(input) {
		_, _ = p.Write([]byte{b})
	}
	if !<-call.armed || !p.ready.Load() || !p.integrated.Load() {
		t.Fatal("lost prompt handshake")
	}
	select {
	case <-call.done:
	default:
		t.Fatal("command not finalized")
	}
	if call.code != 7 || call.output.String() != "output\r\n" || visible.String() != "beforeoutput\r\nafter" {
		t.Fatal("incorrect command or screen boundaries")
	}
}

func TestTerminalProtocolRejectsUnrelatedPromptAndBoundsOutput(t *testing.T) {
	var visible bytes.Buffer
	p, _ := newTerminalProtocol(&visible)
	_, _ = p.Write([]byte("\x1b]777;fk-other:ready\a"))
	if p.ready.Load() {
		t.Fatal("foreign marker enabled assistant input")
	}
	call := &terminalCall{capture: true, done: make(chan struct{})}
	p.call = call
	_, _ = p.Write(bytes.Repeat([]byte("a"), 70<<10))
	_, _ = p.Write(append(bytes.Clone(p.prefix), []byte("ready\a")...))
	if !call.cut || !call.interrupted || call.output.Len() != 64<<10 || p.call != nil {
		t.Fatal("interrupted capture did not release the terminal")
	}
}
