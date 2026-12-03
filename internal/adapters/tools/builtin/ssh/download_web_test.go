package ssh

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"fkteams/internal/domain/session"
)

func checkResumableDownloads(t *testing.T, remoteRoot, localRoot string, call func(string, string, string) string, prompts <-chan string) {
	t.Helper()
	const size = (1 << 20) + 127
	source := filepath.Join(remoteRoot, "blocks.bin")
	data := bytes.Repeat([]byte{0xf3}, size)
	if err := os.WriteFile(source, data, 0600); err != nil {
		t.Fatal(err)
	}
	run := func(agent, name string, args map[string]any) string {
		t.Helper()
		raw, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		return call(agent, name, string(raw))
	}
	confirmed := func() {
		t.Helper()
		select {
		case <-prompts:
		default:
			t.Fatal("missing confirmation")
		}
	}
	start := func(name string) map[string]any {
		t.Helper()
		result := run(session.AssistantAgent, "remote_download_start", map[string]any{"workspace_id": "docs", "remote_path": "blocks.bin", "local_path": name})
		var task struct {
			ID    string `json:"transfer_id"`
			State string
		}
		if err := json.Unmarshal([]byte(result), &task); err != nil || task.ID == "" || task.State != "ready" {
			t.Fatal(result)
		}
		confirmed()
		return map[string]any{"workspace_id": "docs", "transfer_id": task.ID}
	}
	expect := func(agent, name string, args map[string]any, want string) {
		t.Helper()
		if got := run(agent, name, args); !strings.Contains(got, want) {
			t.Fatalf("%s: %s", name, got)
		}
	}
	args := start("complete.bin")
	args["max_blocks"] = 1
	expect(session.AssistantAgent, "remote_transfer_resume", args, `"received_bytes":1048576`)
	delete(args, "max_blocks")
	expect(session.AssistantAgent, "remote_transfer_pause", args, `"state":"paused"`)
	if _, err := os.Stat(filepath.Join(localRoot, "complete.bin")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("partial download published")
	}
	expect("remote", "remote_transfer_status", args, `"received_bytes":1048576`)
	args["workspace_id"] = "other"
	expect("remote", "remote_transfer_resume", args, "error_message")
	args["workspace_id"] = "docs"
	expect("remote", "remote_transfer_resume", args, `"state":"completed"`)
	expect("remote", "remote_transfer_resume", args, `"state":"completed"`)
	if got, err := os.ReadFile(filepath.Join(localRoot, "complete.bin")); err != nil || !bytes.Equal(data, got) {
		t.Fatal("published file differs")
	}

	args = start("changed.bin")
	args["max_blocks"] = 1
	expect(session.AssistantAgent, "remote_transfer_resume", args, `"received_bytes":1048576`)
	delete(args, "max_blocks")
	before, err := os.Stat(source)
	if err != nil {
		t.Fatal(err)
	}
	data[0] ^= 0xff
	if err := os.WriteFile(source, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(source, before.ModTime(), before.ModTime()); err != nil {
		t.Fatal(err)
	}
	expect("remote", "remote_transfer_resume", args, "源文件内容已改变")
	expect("remote", "remote_transfer_cancel", args, `"state":"cancelled"`)
	confirmed()
	expect("remote", "remote_transfer_resume", args, `"state":"cancelled"`)
	if _, err := os.Stat(filepath.Join(localRoot, "changed.bin")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("changed file published")
	}
	args = start("collision.bin")
	target := filepath.Join(localRoot, "collision.bin")
	if err := os.WriteFile(target, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	expect("remote", "remote_transfer_resume", args, "error_message")
	if got, err := os.ReadFile(target); err != nil || string(got) != "existing" {
		t.Fatal("overwrote existing file")
	}
	expect("remote", "remote_transfer_cancel", args, `"state":"cancelled"`)
	confirmed()
}
