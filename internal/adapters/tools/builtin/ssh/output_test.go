package ssh

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	domain "fkteams/internal/domain/remote"
)

func TestOutputSnapshotPagesAndRetention(t *testing.T) {
	var cache outputCache
	w := domain.Workspace{ID: "one", HostID: "host", Root: "/docs"}
	source := "first line\n" + strings.Repeat("文", 9000)
	page := cache.capture(w, []byte(source), true)
	cursor := *page.NextPage
	var got strings.Builder
	for {
		if !page.CaptureTruncated || !utf8.ValidString(page.Output) || len(page.Output) > outputPageBytes {
			t.Fatal("invalid page boundaries or lost capture limit")
		}
		got.WriteString(page.Output)
		if page.NextPage == nil {
			break
		}
		next, err := cache.read(w, *page.NextPage)
		if err != nil {
			t.Fatal(err)
		}
		page = *next
	}
	if got.String() != source {
		t.Fatal("lost or duplicated output")
	}
	bad := cursor
	bad.Offset++
	if _, err := cache.read(w, bad); err == nil {
		t.Fatal("accepted offset inside character")
	}
	cache.items[0].expires = time.Now().Add(-time.Second)
	if _, err := cache.read(w, cursor); err == nil {
		t.Fatal("accepted expired cursor")
	}
	first := cache.capture(w, []byte(source), false).NextPage
	for i := 0; i < 16; i++ {
		cache.capture(w, []byte(source), false)
	}
	if _, err := cache.read(w, *first); err == nil || len(cache.items) != 16 {
		t.Fatal("did not evict old snapshot")
	}
}
