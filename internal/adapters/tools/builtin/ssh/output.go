package ssh

import (
	"crypto/rand"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"fkteams/internal/domain/event"
	domain "fkteams/internal/domain/remote"
)

const outputPageBytes = 8 << 10
const outputCaptureBytes = 1 << 20

type outputSnapshot struct {
	id        string
	workspace domain.Workspace
	text      string
	cut       bool
	expires   time.Time
}

type outputCache struct {
	mu    sync.Mutex
	items []outputSnapshot
}

func (c *outputCache) capture(w domain.Workspace, raw []byte, cut bool) domain.OutputPage {
	s := outputSnapshot{workspace: w, text: strings.ToValidUTF8(string(raw), "?"), cut: cut}
	if len(s.text) <= outputPageBytes {
		return s.page(0)
	}
	s.id = rand.Text()
	s.expires = time.Now().Add(10 * time.Minute)
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.items) >= 16 {
		c.items = slices.Delete(c.items, 0, 1)
	}
	c.items = append(c.items, s)
	return s.page(0)
}

func (c *outputCache) read(w domain.Workspace, cursor domain.OutputCursor) (*domain.OutputPage, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range c.items {
		if s.id != cursor.OutputID || w != s.workspace || w.ID != cursor.WorkspaceID || !time.Now().Before(s.expires) {
			continue
		}
		if cursor.Offset < 0 || cursor.Offset >= len(s.text) || !utf8.RuneStart(s.text[cursor.Offset]) {
			break
		}
		page := s.page(cursor.Offset)
		return &page, nil
	}
	return nil, errors.New("output snapshot or cursor unavailable")
}

func (s outputSnapshot) page(offset int) domain.OutputPage {
	end := min(len(s.text), offset+outputPageBytes)
	page := domain.OutputPage{OutputContinuation: domain.OutputContinuation{CaptureTruncated: s.cut}}
	if end < len(s.text) {
		if last := strings.LastIndexByte(s.text[offset:end], '\n'); last >= 0 {
			end = offset + last + 1
		} else {
			for !utf8.RuneStart(s.text[end]) {
				end--
			}
		}
		page.NextPage = &domain.OutputCursor{WorkspaceID: s.workspace.ID, OutputID: s.id, Offset: end}
		if s.workspace.ID == "" {
			page.NextPage.HostID = s.workspace.HostID
		}
		page.NextTool = event.ActionRemoteOutputRead
	}
	page.Output = s.text[offset:end]
	return page
}
