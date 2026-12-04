package ssh

import (
	"bytes"
	"context"
	"encoding/json"
	"github.com/creack/pty"
	gossh "golang.org/x/crypto/ssh"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"fkteams/internal/app/config"
	appremote "fkteams/internal/app/remote"
	rt "fkteams/internal/ports/runtime"
	"github.com/gorilla/websocket"
)

func checkTerminalSessions(t *testing.T, w *probeWeb, results <-chan string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("requires a Unix PTY")
	}
	if err := exec.Command("bash", "-c", "(( BASH_VERSINFO[0] > 4 || BASH_VERSINFO[0] == 4 && BASH_VERSINFO[1] >= 4 ))").Run(); err != nil {
		t.Skip("requires Bash 4.4+")
	}
	const path = "remote/admin/hosts/server/terminals"
	const prompt = "\x1b[32mfixture\x1b[0m$ "
	open := func() appremote.TerminalInfo {
		var info appremote.TerminalInfo
		if err := json.Unmarshal(w.request(t, "POST", path, nil, 200), &info); err != nil || info.ID == "" || info.User != "reader" {
			t.Fatal("missing SSH session", err)
		}
		return info
	}
	first, second := open(), open()
	dial := func(id, offset, origin string, want int) *websocket.Conn {
		t.Helper()
		dialer := websocket.Dialer{Jar: w.client.Jar}
		headers := http.Header{"Origin": []string{origin}}
		url := "ws" + strings.TrimPrefix(w.url, "http") + "/api/fkteams/" + path + "/" + id + "/socket?after=" + offset
		conn, res, err := dialer.Dial(url, headers)
		if res == nil || res.StatusCode != want {
			t.Fatalf("terminal handshake: %v, want %d", err, want)
		}
		if err != nil {
			res.Body.Close()
			return nil
		}
		t.Cleanup(func() { _ = conn.Close() })
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		return conn
	}
	read := func(ws *websocket.Conn, wants ...string) {
		t.Helper()
		var seen bytes.Buffer
		_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
		for {
			kind, data, err := ws.ReadMessage()
			if err != nil {
				t.Fatalf("waiting for %q: %v; output %q", wants, err, seen.String())
			}
			if kind == websocket.BinaryMessage {
				seen.Write(data)
				for len(wants) > 0 {
					idx := bytes.Index(seen.Bytes(), []byte(wants[0]))
					if idx < 0 {
						break
					}
					seen.Next(idx + len(wants[0]))
					wants = wants[1:]
				}
				if len(wants) == 0 {
					return
				}
			}
		}
	}
	send := func(ws *websocket.Conn, data string) {
		t.Helper()
		if err := ws.WriteMessage(websocket.BinaryMessage, []byte(data)); err != nil {
			t.Fatal(err)
		}
	}

	dial(first.ID, "0", "https://other.invalid", 403)
	a := dial(first.ID, "0", w.url, 101)
	if err := a.WriteJSON(map[string]int{"cols": 100, "rows": 40}); err != nil {
		t.Fatal(err)
	}
	read(a, prompt)
	send(a, "cd 'work dir' && export FK_SHARED_TEST=first\r")
	read(a, prompt)
	b := dial(second.ID, "0", w.url, 101)
	read(b, prompt)
	send(b, "printf 'second-%s\\n' shell\r")
	read(b, "second-shell")
	_ = a.Close()
	a = dial(first.ID, "2", w.url, 101)
	read(a, "FK_SHARED_TEST=first")
	waitReady := func() {
		t.Helper()
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			var state appremote.TerminalInfo
			_ = json.Unmarshal(w.request(t, "GET", path+"/"+first.ID, nil, 200), &state)
			if state.Ready && state.Task == "" {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("empty shell prompt unavailable")
	}
	waitReady()
	send(a, "echo half")
	read(a, "echo half")
	controlPath := path + "/" + first.ID + "/control"
	var reserved appremote.TerminalInfo
	req := func(cmd string) map[string]any {
		args, _ := json.Marshal(map[string]any{"run": map[string]string{"command": cmd}})
		invocation, _ := json.Marshal(rt.ToolInvocation{Name: "remote_terminal", Arguments: string(args)})
		return map[string]any{"message": string(invocation), "terminal": map[string]string{"host": "server", "id": first.ID, "control": reserved.Control}}
	}
	w.request(t, "PUT", controlPath, map[string]any{"assistant": true}, 409)
	w.request(t, "POST", "stream/start", req("pwd"), 409)
	send(a, "-line\r")
	read(a, "half-line")
	assistant := func(cmd, want string, execute bool) {
		t.Helper()
		waitReady()
		w.request(t, "POST", "stream/start", req(cmd), 200)
		var state appremote.TerminalInfo
		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			state = appremote.TerminalInfo{}
			if err := json.Unmarshal(w.request(t, "GET", path+"/"+first.ID, nil, 200), &state); err != nil {
				t.Fatal(err)
			}
			if state.Proposal != nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if state.Proposal == nil || state.Proposal.Command != cmd {
			t.Fatal("missing exact proposal", state.Proposal)
		}
		w.request(t, "POST", path+"/"+second.ID+"/proposals/"+state.Proposal.ID, map[string]bool{"execute": true}, 409)
		review := path + "/" + first.ID + "/proposals/" + state.Proposal.ID
		w.request(t, "POST", review, map[string]bool{"execute": execute}, 200)
		w.request(t, "POST", review, map[string]bool{"execute": true}, 409)

		select {
		case result := <-results:
			if !strings.Contains(result, want) {
				t.Fatalf("shared shell result %s, want %s", result, want)
			}
		case <-time.After(6 * time.Second):
			t.Fatal("assistant did not finish")
		}
	}
	waitReady()
	if err := json.Unmarshal(w.request(t, "PUT", controlPath, map[string]any{"assistant": true}, 200), &reserved); err != nil || reserved.Control == "" {
		t.Fatal("missing terminal reservation", err)
	}
	oversized := req("pwd")
	oversized["terminal"].(map[string]string)["screen"] = strings.Repeat("界", 1366)
	w.request(t, "POST", "stream/start", oversized, 400)
	send(a, "cd /\r")
	assistant("touch rejected", "已被拒绝", false)
	assistant("printf 'shutdown check'", `"exit_code":0`, true)
	assistant("test ! -e rejected && printf '%s\\n' reviewed > result\ncat result | tr a-z A-Z", "REVIEWED", true)
	assistant("pwd", "/work dir", true)
	read(a, prompt+"pwd\r\n", "/work dir\r\ncontext", prompt)
	waitReady()
	before := config.Snapshot()
	t.Cleanup(func() {
		if err := config.Save(before); err != nil {
			t.Error(err)
		}
	})
	policy := config.Snapshot()
	policy.Tools.Approval.AutoApprove = []string{"command"}
	if err := config.Save(policy); err != nil {
		t.Fatal(err)
	}
	w.request(t, "POST", "stream/start", req("date -u"), 200)
	select {
	case result := <-results:
		if !strings.Contains(result, `"exit_code":0`) {
			t.Fatalf("expected approved diagnostic to finish, got %s", result)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("global command approval did not dispatch the diagnostic")
	}
	assistant("cd ..", `"exit_code":0`, true)
	waitReady()
	policy.Tools.Approval.AutoApproveTerminal = true
	if err := config.Save(policy); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ command, want string }{
		{"printf 'automatic terminal'", `"exit_code":0`},
		{"printf 'shutdown check'", `"exit_code":0`},
	} {
		waitReady()
		w.request(t, "POST", "stream/start", req(tc.command), 200)
		select {
		case result := <-results:
			if !strings.Contains(result, tc.want) {
				t.Fatalf("automatic terminal result %s, want %s", result, tc.want)
			}
		case <-time.After(6 * time.Second):
			t.Fatalf("automatic terminal command %q did not finish", tc.command)
		}
	}
	waitReady()
	w.request(t, "PUT", controlPath, map[string]any{"assistant": false, "control": reserved.Control}, 200)
	w.request(t, "POST", "stream/start", req("pwd"), 409)
	send(a, "test \"${PWD##*/}\" != 'work dir' && printf 'returned:%s\\n' \"$FK_SHARED_TEST\"\r")
	read(a, "returned:first")
	var log struct {
		Items []struct {
			Command  string
			Output   string
			Finished bool
		}
	}
	if err := json.Unmarshal(w.request(t, "GET", "remote/admin/hosts/server/terminal", nil, 200), &log); err != nil {
		t.Fatal(err)
	}
	recorded := false
	for _, item := range log.Items {
		if item.Command == "pwd" && item.Finished && strings.Contains(item.Output, "/work dir") && !strings.Contains(item.Output, "fixture") {
			recorded = true
		}
	}
	if !recorded {
		t.Fatal("shared command was not recorded for its host")
	}
	w.request(t, "DELETE", path+"/"+first.ID, nil, 200)
	w.request(t, "GET", path+"/"+first.ID, nil, 403)
	send(b, "printf 'still-%s\\n' here\r")
	read(b, "still-here")
	w.request(t, "DELETE", path+"/"+second.ID, nil, 200)
}

var fixtureShellNonce = regexp.MustCompile(`fk-([A-Z2-7]{26}):`)

// 只接受本实现生成的启动器，在临时 HOME 和真实 PTY 中检查用户与助手共享的状态。
func serveTerminalFixture(ch gossh.Channel, reqs <-chan *gossh.Request, req *gossh.Request, line string) bool {
	match := fixtureShellNonce.FindStringSubmatch(line)
	if len(match) != 2 || terminalLaunch(match[1]) != line {
		return false
	}
	dir, err := os.MkdirTemp("", "fk-shell-test")
	if err != nil {
		_ = req.Reply(false, nil)
		return true
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, ".bashrc"), []byte(`PS1='context\n\[\e[32m\]fixture\[\e[0m\]$ '
`), 0600); err != nil {
		_ = req.Reply(false, nil)
		return true
	}
	_ = os.Mkdir(filepath.Join(dir, "work dir"), 0700)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", line)
	cmd.Dir = dir
	cmd.Env = []string{"TERM=xterm-256color", "PATH=" + os.Getenv("PATH"), "HOME=" + dir, "PS1=fixture$ ", "HISTFILE=/dev/null"}
	tty, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 24, Cols: 80})
	if err != nil {
		_ = req.Reply(false, nil)
		return true
	}
	defer tty.Close()
	_ = req.Reply(true, nil)
	inputDone := make(chan struct{})
	go func() { defer close(inputDone); _, _ = io.Copy(tty, ch); cancel() }()
	sizeDone := make(chan struct{})
	go func() {
		defer close(sizeDone)
		for r := range reqs {
			var size struct{ Cols, Rows, Width, Height uint32 }
			if r.Type == "window-change" && gossh.Unmarshal(r.Payload, &size) == nil {
				_ = pty.Setsize(tty, &pty.Winsize{Rows: uint16(size.Rows), Cols: uint16(size.Cols)})
			}
		}
	}()
	_, _ = io.Copy(ch, tty)
	_ = cmd.Wait()
	_ = ch.Close()
	<-inputDone
	<-sizeDone
	return true
}
