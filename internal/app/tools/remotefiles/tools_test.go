package remotefiles

import (
	"strings"
	"testing"
	"unicode/utf8"

	port "fkteams/internal/ports/remote"
)

func TestReadFileContinuesAtCharacterBoundaryAndRejectsVersionChanges(t *testing.T) {
	data := []byte(strings.Repeat("文", 7000))
	if got := describeFile(nil, port.ErrFileTooLarge, fileInput{}); !strings.Contains(got.ErrorMessage, "remote_download_start") {
		t.Fatal("missing large-file fallback")
	}
	first := describeFile(data, nil, fileInput{WorkspaceID: "w", Path: "f"})
	if first.NextPage == nil || first.NextTool != "remote_read" || first.Version != "" || !utf8.ValidString(first.Text) || first.NextPage.Path != "f" || first.NextPage.WorkspaceID != "w" {
		t.Fatal("invalid first page")
	}
	last := describeFile(data, nil, *first.NextPage)
	if last.NextPage != nil || last.Version == "" || first.Text+last.Text != string(data) {
		t.Fatal("invalid final page")
	}
	changed := append(data, 'a')
	if got := describeFile(changed, nil, *first.NextPage); got.ErrorMessage == "" || got.Text != "" {
		t.Fatal("mixed file versions")
	}
	bad := *first.NextPage
	bad.Offset++
	if got := describeFile(data, nil, bad); got.ErrorMessage == "" {
		t.Fatal("accepted offset inside character")
	}
}
