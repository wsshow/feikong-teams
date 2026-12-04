package file

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func applyPatch(t *testing.T, ft *FileTools, patch string) *FilePatchResponse {
	t.Helper()
	resp, err := ft.FilePatch(t.Context(), &FilePatchRequest{Patch: patch})
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func TestPatchCountsAndUnnumberedHunks(t *testing.T) {
	ft, dir := newTestFileTools(t)
	p := filepath.Join(dir, "page")
	if err := os.WriteFile(p, []byte("title\r\nfirst\r\nshared\r\nlast\r\n"), 0750); err != nil {
		t.Fatal(err)
	}
	patch := "--- page\n+++ page\n@@ -50,1 +50,1 @@\n title\n-first\n+one\n+two\n shared\n@@\n shared\n-last\n+three\n"
	resp := applyPatch(t, ft, patch)
	got, err := os.ReadFile(p)
	if resp.ErrorMessage != "" || err != nil || string(got) != "title\r\none\r\ntwo\r\nshared\r\nthree\r\n" {
		t.Fatalf("%+v, %q, %v", resp, got, err)
	}
	info, err := os.Stat(p)
	if err != nil || info.Mode().Perm() != 0750 {
		t.Fatalf("mode: %v, %v", info, err)
	}
}

func TestPatchReportsMixedResultsAndSupportsTargetedRetry(t *testing.T) {
	ft, dir := newTestFileTools(t)
	path := filepath.Join(dir, "a")
	if err := os.WriteFile(path, []byte("old\n"), 0644); err != nil {
		t.Fatal(err)
	}
	resp := applyPatch(t, ft, "--- a\n+++ a\n@@\n-old\n+new\n@@\n-missing\n+other\n--- /dev/null\n+++ sub/b\n@@\n+created\n")
	if resp.ErrorMessage == "" || !strings.Contains(resp.ErrorMessage, "hunk #2") || resp.Failed != 1 || resp.Succeeded != 1 || resp.Results[0].Success || !resp.Results[1].Success {
		t.Fatalf("%+v", resp)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "old\n" {
		t.Fatalf("partial write %q %v", got, err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "sub", "b")); err != nil || string(got) != "created\n" {
		t.Fatalf("creation: %q %v", got, err)
	}
	if resp := applyPatch(t, ft, "--- a\n+++ a\n@@\n-old\n+new\n"); resp.ErrorMessage != "" {
		t.Fatal(resp)
	}
}

func TestPatchRefusesUnsafeOrAmbiguousChanges(t *testing.T) {
	ft, dir := newTestFileTools(t)
	path := filepath.Join(dir, "a")
	const before = "same\nunique\nsame\n"
	if err := os.WriteFile(path, []byte(before), 0644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ patch, reason string }{
		{"--- a\n+++ a\n@@\n-same\n+edited", "ambiguous"},
		{"--- a\n+++ a\n@@\n+anywhere", "context"},
		{"--- a\n+++ a\n@@ -999,0 +999 @@\n+outside", "position"},
		{"--- a\n+++ a\n@@\n unique", "no changes"},
		{"--- /dev/null\n+++ a\n@@\n+overwrite", "exist"},
		{"--- a\n+++ /dev/null\n@@\n-same", "entire"},
		{"--- a\n+++ /dev/null\n@@\n-same\n- unique\n-same", "exactly"},
		{"--- a\n+++ /dev/null", "no hunks"},
		{"--- a\n+++ renamed\n@@\n-unique\n+new", "renaming"},
		{"--- a\n+++ a\n@@\n-unique\n+new\n--- ./a\n+++ ./a\n@@\n-new\n+again", "duplicate"},
		{"--- a\n+++ a\n@@\n-unique\n+new\n@@\n-unique\n+other", "overlaps"},
	} {
		if resp := applyPatch(t, ft, tc.patch); !strings.Contains(resp.ErrorMessage, tc.reason) {
			t.Errorf("%q: %+v", tc.patch, resp)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != before {
			t.Fatalf("changed on failure: %q %v", got, err)
		}
	}
}

func TestPatchWorkspaceBoundary(t *testing.T) {
	ft, dir := newTestFileTools(t)
	out := t.TempDir()
	target := filepath.Join(out, "data")
	if err := os.WriteFile(target, []byte("old\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(out, filepath.Join(dir, "link")); err != nil {
		t.Skip(err)
	}
	for _, patch := range []string{
		fmt.Sprintf("--- %s\n+++ %s\n@@\n-old\n+new", target, target),
		"--- /dev/null\n+++ link/new\n@@\n+created",
		"--- link/data\n+++ /dev/null\n@@\n-old",
		"--- /dev/null\n+++ ../outside\n@@\n+created",
	} {
		if resp := applyPatch(t, ft, patch); resp.ErrorMessage == "" {
			t.Fatalf("accepted %q", patch)
		}
	}
	if got, err := os.ReadFile(target); err != nil || string(got) != "old\n" {
		t.Fatalf("outside changed: %q %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(out, "new")); !os.IsNotExist(err) {
		t.Fatalf("outside created: %v", err)
	}
}

func TestPatchCancelledAndBinaryInput(t *testing.T) {
	ft, dir := newTestFileTools(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	resp, err := ft.FilePatch(ctx, &FilePatchRequest{Patch: "--- /dev/null\n+++ new\n@@\n+new"})
	if err != nil || resp.ErrorMessage == "" {
		t.Fatalf("%+v, %v", resp, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "new")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "binary")
	if err := os.WriteFile(path, []byte("head\n\x00\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if resp := applyPatch(t, ft, "--- binary\n+++ binary\n@@\n-head\n+new"); !strings.Contains(resp.ErrorMessage, "UTF-8") {
		t.Fatal(resp)
	}
}

func TestPatchDetectsReplacementBeforeCommit(t *testing.T) {
	ft, dir := newTestFileTools(t)
	path := filepath.Join(dir, "file")
	if err := os.WriteFile(path, []byte("old"), 0644); err != nil {
		t.Fatal(err)
	}
	a := fsAccessor{ctx: t.Context(), ft: ft}
	if _, err := a.ReadFile("file"); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "other")
	if err := os.WriteFile(other, []byte("new"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(other, path); err != nil {
		t.Fatal(err)
	}
	if err := a.WriteFile("file", "patch"); err == nil {
		t.Fatal("overwrote replacement")
	}
	if err := a.DeleteFile("file"); err == nil {
		t.Fatal("removed replacement")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "new" {
		t.Fatalf("%q %v", got, err)
	}
}
