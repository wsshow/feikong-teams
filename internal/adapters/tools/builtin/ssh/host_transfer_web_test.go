package ssh

import (
	"bytes"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	appremote "fkteams/internal/app/remote"
)

func checkBrowserTransfers(t *testing.T, browser, isolated *probeWeb, root string) {
	t.Helper()
	upload := func(w *probeWeb, destination string, content []byte, want int) {
		t.Helper()
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		if err := form.WriteField("path", destination); err != nil {
			t.Fatal(err)
		}
		file, err := form.CreateFormFile("file", "fixture.bin")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := file.Write(content); err != nil {
			t.Fatal(err)
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		req, err := http.NewRequest(http.MethodPost, w.url+"/api/fkteams/remote/admin/hosts/server/file/upload", &body)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", form.FormDataContentType())
		resp, err := w.client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("upload returned %d, want %d", resp.StatusCode, want)
		}
	}
	assertFile := func(name string, expected []byte) {
		t.Helper()
		got, err := os.ReadFile(name)
		if err != nil || !bytes.Equal(got, expected) {
			t.Fatalf("incorrect transfer contents: %v", err)
		}
	}
	source := filepath.Join(root, "upload.bin")
	content := []byte{0, 255, 3, 9}
	upload(browser, source, content, 200)
	assertFile(source, content)
	upload(browser, source, []byte("different"), 409)
	assertFile(source, content)
	upload(isolated, filepath.Join(root, "isolated.bin"), content, 428)
	upload(browser, root+"/../escape", content, 400)
	upload(browser, filepath.Join(root, "large"), make([]byte, appremote.HostTransferLimit+1), 413)
	if runtime.GOOS != "windows" {
		external := t.TempDir()
		link := filepath.Join(root, "transfer-link")
		if err := os.Symlink(external, link); err != nil {
			t.Fatal(err)
		}
		upload(browser, filepath.Join(link, "escape"), content, 502)
		if _, err := os.Lstat(filepath.Join(external, "escape")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("upload followed symbolic link")
		}
	}

	target := filepath.Join(root, "synced.bin")
	const sync = "remote/admin/hosts/server/file/sync"
	body := map[string]string{"path": source, "target_host": "second", "target_path": target}
	var preview appremote.HostSyncPreview
	if err := json.Unmarshal(browser.request(t, "POST", sync, body, 200), &preview); err != nil || preview.Version == "" || preview.Overwrite {
		t.Fatalf("invalid preview: %+v %v", preview, err)
	}
	if _, err := os.Stat(target); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("preview wrote the target")
	}
	updated := []byte("after preview")
	if err := os.WriteFile(source, updated, 0600); err != nil {
		t.Fatal(err)
	}
	body["version"] = preview.Version
	browser.request(t, "POST", sync, body, 409)
	delete(body, "version")
	if err := json.Unmarshal(browser.request(t, "POST", sync, body, 200), &preview); err != nil {
		t.Fatal(err)
	}
	body["version"] = preview.Version
	browser.request(t, "POST", sync, body, 200)
	assertFile(target, updated)
	if err := os.WriteFile(source, content, 0600); err != nil {
		t.Fatal(err)
	}
	delete(body, "version")
	if err := json.Unmarshal(browser.request(t, "POST", sync, body, 200), &preview); err != nil || !preview.Overwrite || preview.Identical {
		t.Fatalf("replacement was not identified: %+v %v", preview, err)
	}
	body["version"] = preview.Version
	isolated.request(t, "POST", sync, body, 428)
	assertFile(target, updated)
	browser.request(t, "POST", sync, body, 200)
	assertFile(target, content)
}
