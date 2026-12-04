package remote

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"fkteams/internal/app/config"
	d "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
)

type memoryShell struct{ bytes.Buffer }

func (*memoryShell) Ready() bool      { return true }
func (*memoryShell) Integrated() bool { return true }
func (*memoryShell) RunApproved(context.Context, d.Workspace, string) (*d.CommandResult, error) {
	return nil, port.ErrDenied
}
func (*memoryShell) Resize(int, int) error { return nil }
func (*memoryShell) Close() error          { return nil }
func (*memoryShell) Wait() error           { return nil }

func TestTerminalTaskIsolationAndHandback(t *testing.T) {
	c := NewCatalog(nil, nil)
	key := browserKey{"browser", "first"}
	other := browserKey{"browser", "second"}
	shell := &memoryShell{}
	terminal := &Terminal{info: TerminalInfo{ID: "id", Host: key.host, User: "user"}, shell: shell, changed: make(chan struct{})}
	c.browsers[key] = &browserLease{touched: time.Now(), terminals: map[string]*Terminal{"id": terminal}}
	c.browsers[other] = &browserLease{touched: time.Now()}
	base := WithBrowserScope(context.Background(), key.scope)
	ctx, cancel := context.WithCancel(WithBrowserEditOwner(WithDirectAccess(base, c, "owner", "remote", func() bool { return true }), nil))
	defer cancel()
	task, release, err := c.BindTerminalTask(ctx, key.host, "id", "", "task", cancel)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if ids := AgentConnectedHosts(task, "remote"); len(ids) != 1 || ids[0] != key.host {
		t.Fatal("cross-host access", ids)
	}
	if _, _, err := c.fileTarget(task, "unrelated", []d.Principal{{Kind: "user", ID: "owner"}, {Kind: "agent", ID: "remote"}}, true); !errors.Is(err, port.ErrDenied) {
		t.Fatal("workspace access leaked")
	}
	if err := terminal.Send([]byte("typed")); !errors.Is(err, port.ErrDenied) {
		t.Fatal("concurrent writers allowed")
	}
	if _, _, err := c.BindTerminalTask(ctx, key.host, "id", "", "second", cancel); !errors.Is(err, port.ErrDenied) {
		t.Fatal("duplicate handoff allowed")
	}
	wrong := port.WithAdminAuditActor(WithBrowserScope(context.Background(), "different"), d.Principal{Kind: "user", ID: "owner"})
	if _, err := c.BrowserTerminal(wrong, key.host, "id", true); err == nil {
		t.Fatal("terminal leaked to other browser")
	}
	_, _, _, changed := terminal.ReadAfter(0)
	cancel()
	select {
	case <-changed:
	case <-time.After(time.Second):
		t.Fatal("control not returned on cancel")
	}
	if err := terminal.Send([]byte("mine")); err != nil || shell.String() != "mine" {
		t.Fatal("input not restored", err)
	}
	if _, _, err := DirectAccess(task, "remote"); !errors.Is(err, port.ErrDenied) {
		t.Fatal("cancelled task retained access")
	}
}

func TestTerminalOutputReplay(t *testing.T) {
	term := &Terminal{changed: make(chan struct{})}
	_, _ = term.Write(bytes.Repeat([]byte("a"), terminalBufferSize))
	_, _ = term.Write([]byte("end"))
	_, start, output, _ := term.ReadAfter(1)
	if start != 3 || len(output) != terminalBufferSize || !bytes.HasSuffix(output, []byte("end")) {
		t.Fatal("incorrect bounded replay")
	}
	_, start, output, _ = term.ReadAfter(terminalBufferSize)
	if start != terminalBufferSize || string(output) != "end" {
		t.Fatal("incorrect resume cursor")
	}
}

func TestTerminalControlAcrossTasksAndReclaim(t *testing.T) {
	c := NewCatalog(nil, nil)
	key := browserKey{"browser", "host"}
	term := &Terminal{info: TerminalInfo{ID: "id", User: "ops"}, shell: &memoryShell{}, changed: make(chan struct{})}
	c.browsers[key] = &browserLease{touched: time.Now(), terminals: map[string]*Terminal{"id": term}}
	base := WithBrowserScope(context.Background(), key.scope)
	caller := WithBrowserEditOwner(WithDirectAccess(base, c, "owner", "remote", func() bool { return true }), nil)
	if err := term.SetAssistantControl(true, ""); err != nil {
		t.Fatal(err)
	}
	control := term.Info().Control
	ctx, cancel := context.WithCancel(caller)
	defer cancel()
	if control == "" || !errors.Is(term.Send([]byte("typed")), port.ErrDenied) {
		t.Fatal("terminal accepts manual input during composition")
	}
	if _, _, err := c.BindTerminalTask(ctx, key.host, "id", "", "stale", cancel); !errors.Is(err, port.ErrDenied) {
		t.Fatal("unreserved submission took control", err)
	}
	_, release, err := c.BindTerminalTask(ctx, key.host, "id", control, "first", cancel)
	if err != nil {
		t.Fatal(err)
	}
	release()
	if term.Info().Control != control || !errors.Is(term.Send([]byte("typed")), port.ErrDenied) {
		t.Fatal("control lost between instructions")
	}
	_, release, err = c.BindTerminalTask(ctx, key.host, "id", control, "second", cancel)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if err := term.SetAssistantControl(false, control); err != nil || ctx.Err() == nil {
		t.Fatal("reclaim did not cancel task", err)
	}
	release()
	if err := term.Send([]byte("pwd")); err != nil {
		t.Fatal(err)
	}
	if err := term.SetAssistantControl(true, ""); err != nil {
		t.Fatal(err)
	}
	if err := term.SetAssistantControl(false, control); !errors.Is(err, port.ErrDenied) {
		t.Fatal("stale reclaim succeeded")
	}
	if _, _, err := c.BindTerminalTask(caller, key.host, "id", control, "stale", cancel); !errors.Is(err, port.ErrDenied) {
		t.Fatal("stale submission succeeded", err)
	}
}

func TestTerminalReviewRejectsInvisibleCommandsAndStaleDecisions(t *testing.T) {
	for _, cmd := range []string{"", "  ", "pwd\rwhoami", "x\x1b[2J", "a\u202eb", string(bytes.Repeat([]byte("x"), 4097))} {
		if validReviewCommand(cmd) {
			t.Fatalf("accepted hidden or oversized command %q", cmd)
		}
	}
	if !validReviewCommand("pwd\nprintf '完成'") {
		t.Fatal("rejected visible multiline command")
	}
	term := &Terminal{info: TerminalInfo{Control: "control", Task: "task", Proposal: &TerminalProposal{ID: "old", Command: "pwd"}}, changed: make(chan struct{}), decision: make(chan bool, 1)}
	waiter := term.decision
	if err := term.DecideCommand("other", true); !errors.Is(err, port.ErrDenied) {
		t.Fatal(err)
	}
	term.finish()
	if <-waiter || term.Info().Proposal != nil {
		t.Fatal("closed terminal retained a proposal")
	}
	if err := term.DecideCommand("old", true); !errors.Is(err, port.ErrDenied) {
		t.Fatal(err)
	}
}

func TestTerminalCommandUsesGlobalDiagnosticApproval(t *testing.T) {
	for _, tc := range []struct {
		stores  []string
		command string
		want    bool
	}{
		{nil, "whoami", false},
		{[]string{"file", "git"}, "whoami", false},
		{[]string{"command"}, "whoami", true},
		{[]string{"all"}, "systemctl is-active app.service", true},
		{[]string{"all"}, "systemctl is-active\napp.service", false},
		{[]string{"command"}, "whoami > out", false},
		{[]string{"all"}, "whoami; date -u", false},
		{[]string{"all"}, "systemctl restart app.service", false},
	} {
		if got := autoApproveTerminalCommand(tc.command, config.ToolApprovalSettings{AutoApprove: tc.stores}); got != tc.want {
			t.Errorf("auto approval for %q with %v = %v, want %v", tc.command, tc.stores, got, tc.want)
		}
	}
}

func TestTerminalCommandExplicitAutoApproval(t *testing.T) {
	policy := config.ToolApprovalSettings{AutoApproveTerminal: true}
	for _, command := range []string{"whoami", "echo hello > file", "systemctl restart app.service", "pwd\nprintf 'done'"} {
		if !autoApproveTerminalCommand(command, policy) {
			t.Errorf("explicit terminal approval did not allow %q", command)
		}
	}
	for _, command := range []string{"", "pwd\rwhoami", "x\x1b[2J"} {
		if validReviewCommand(command) {
			t.Errorf("explicit approval must not make invalid command valid: %q", command)
		}
	}
}

func TestResumeTerminalTaskRequiresOriginalSessionAndControl(t *testing.T) {
	c := NewCatalog(nil, nil)
	key := browserKey{"browser", "host"}
	term := &Terminal{info: TerminalInfo{ID: "id", Control: "current"}, shell: &memoryShell{}, changed: make(chan struct{})}
	c.browsers[key] = &browserLease{touched: time.Now(), terminals: map[string]*Terminal{"id": term}}
	base := WithBrowserScope(context.Background(), key.scope)
	caller := WithBrowserEditOwner(WithDirectAccess(base, c, "owner", "remote", func() bool { return true }), nil)
	first, cancelFirst := context.WithCancel(caller)
	defer cancelFirst()
	_, releaseFirst, err := c.BindTerminalTask(first, key.host, "id", "current", "original", cancelFirst)
	if err != nil {
		t.Fatal(err)
	}
	releaseFirst()
	ctx, cancel := context.WithCancel(caller)
	defer cancel()
	for _, pair := range [][2]string{{"current", "other-session"}, {"old", "original"}, {"", "original"}} {
		if _, _, err := c.ResumeTerminalTask(ctx, key.host, "id", pair[0], pair[1], cancel); !errors.Is(err, port.ErrDenied) {
			t.Fatalf("resumed with mismatched terminal ownership: %v", err)
		}
	}
	_, release, err := c.ResumeTerminalTask(ctx, key.host, "id", "current", "original", cancel)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	releaseFirst()
	if got := term.Info().Task; got != "original" {
		t.Fatalf("old release cleared the resumed task: %q", got)
	}
}
