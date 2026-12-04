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
		result := run(session.AssistantAgent, "remote_transfer/start_download", map[string]any{"workspace_id": "docs", "remote_path": "blocks.bin", "local_path": name})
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
	expect(session.AssistantAgent, "remote_transfer/resume", args, `"received_bytes":1048576`)
	delete(args, "max_blocks")
	expect(session.AssistantAgent, "remote_transfer/pause", args, `"state":"paused"`)
	if _, err := os.Stat(filepath.Join(localRoot, "complete.bin")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("partial download published")
	}
	expect("remote", "remote_transfer/status", args, `"received_bytes":1048576`)
	args["workspace_id"] = "other"
	expect("remote", "remote_transfer/resume", args, "error_message")
	args["workspace_id"] = "docs"
	expect("remote", "remote_transfer/resume", args, `"state":"completed"`)
	expect("remote", "remote_transfer/resume", args, `"state":"completed"`)
	if got, err := os.ReadFile(filepath.Join(localRoot, "complete.bin")); err != nil || !bytes.Equal(data, got) {
		t.Fatal("published file differs")
	}

	upload := func(path string) map[string]any {
		t.Helper()
		out := run("remote", "remote_transfer/start_upload", map[string]any{"workspace_id": "docs", "remote_path": path, "local_path": "complete.bin"})
		var task struct {
			ID string `json:"transfer_id"`
		}
		if err := json.Unmarshal([]byte(out), &task); err != nil || !strings.HasPrefix(task.ID, "up-") {
			t.Fatal(out)
		}
		confirmed()
		return map[string]any{"workspace_id": "docs", "transfer_id": task.ID, "max_blocks": 1}
	}
	expect("remote", "remote_transfer/start_upload", map[string]any{"workspace_id": "docs", "remote_path": "../escape", "local_path": "complete.bin"}, "error_message")
	up := upload("uploaded-large.bin")
	expect("remote", "remote_transfer/resume", up, `"received_bytes":1048576`)
	delete(up, "max_blocks")
	expect("remote", "remote_transfer/pause", up, `"state":"paused"`)
	if _, err := os.Stat(filepath.Join(remoteRoot, "uploaded-large.bin")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("published partial upload")
	}
	up["workspace_id"] = "wrong"
	expect("remote", "remote_transfer/resume", up, "error_message")
	up["workspace_id"] = "docs"
	delete(up, "max_blocks")
	expect("remote", "remote_transfer/resume", up, `"state":"completed"`)
	expect("remote", "remote_transfer/resume", up, `"state":"completed"`)
	if got, err := os.ReadFile(filepath.Join(remoteRoot, "uploaded-large.bin")); err != nil || !bytes.Equal(got, data) {
		t.Fatal("binary upload differs")
	}
	up = upload("tampered.bin")
	expect("remote", "remote_transfer/resume", up, `"received_bytes":1048576`)
	expect("remote", "remote_transfer/resume", up, `"received_bytes":1048703`)
	part := filepath.Join(remoteRoot, ".fkteams-upload-"+strings.TrimPrefix(up["transfer_id"].(string), "up-")+"-00")
	if err := os.WriteFile(part, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	expect("remote", "remote_transfer/resume", up, "error_message")
	delete(up, "max_blocks")
	expect("remote", "remote_transfer/cancel", up, `"state":"cancelled"`)
	confirmed()
	if _, err := os.Stat(filepath.Join(remoteRoot, "tampered.bin")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("published tampered upload")
	}
	up = upload("cancel-upload.bin")
	expect("remote", "remote_transfer/resume", up, `"received_bytes":1048576`)
	delete(up, "max_blocks")
	expect("remote", "remote_transfer/cancel", up, `"state":"cancelled"`)
	confirmed()
	if parts, err := filepath.Glob(filepath.Join(remoteRoot, ".fkteams-upload-*")); err != nil || len(parts) != 0 {
		t.Fatal("upload staging remains", parts, err)
	}
	args = start("changed.bin")
	args["max_blocks"] = 1
	expect(session.AssistantAgent, "remote_transfer/resume", args, `"received_bytes":1048576`)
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
	expect("remote", "remote_transfer/resume", args, "源文件内容已改变")
	expect("remote", "remote_transfer/cancel", args, `"state":"cancelled"`)
	confirmed()
	expect("remote", "remote_transfer/resume", args, `"state":"cancelled"`)
	if _, err := os.Stat(filepath.Join(localRoot, "changed.bin")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("changed file published")
	}
	args = start("collision.bin")
	target := filepath.Join(localRoot, "collision.bin")
	if err := os.WriteFile(target, []byte("existing"), 0600); err != nil {
		t.Fatal(err)
	}
	expect("remote", "remote_transfer/resume", args, "error_message")
	if got, err := os.ReadFile(target); err != nil || string(got) != "existing" {
		t.Fatal("overwrote existing file")
	}
	expect("remote", "remote_transfer/cancel", args, `"state":"cancelled"`)
	confirmed()
}
