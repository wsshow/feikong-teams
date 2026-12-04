package ssh

import (
	"context"
	"crypto/rand"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	domain "fkteams/internal/domain/remote"
	gossh "golang.org/x/crypto/ssh"
)

// 每个登录连接独享回放；只在内存保存最近 32 条命令的前 8 KiB。
type commandMonitor struct {
	mu      sync.Mutex
	scope   string
	version uint64
	next    uint64
	entries []*commandActivity
}

type commandActivity struct {
	workspace domain.Workspace
	meta      domain.CommandActivity
	monitor   *commandMonitor
	output    []byte
}

func (m *commandMonitor) begin(w domain.Workspace, command string) *commandActivity {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.next++
	m.version++
	record := &commandActivity{workspace: w, meta: domain.CommandActivity{ID: m.next, Command: command, StartedAt: time.Now().UnixMilli()}, monitor: m}
	if len(m.entries) == 32 {
		m.entries = append(m.entries[:0], m.entries[1:]...)
	}
	m.entries = append(m.entries, record)
	return record
}

func (e *commandActivity) Write(data []byte) (int, error) {
	m := e.monitor
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(data) == 0 || e.meta.Truncated {
		return len(data), nil
	}
	n := min(len(data), outputPageBytes-len(e.output))
	e.output = append(e.output, data[:n]...)
	e.meta.Truncated = n < len(data)
	m.version++
	return len(data), nil
}

func (s *browserFiles) CommandActivity(w domain.Workspace, after string) domain.TerminalSnapshot {
	m := &s.monitor
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.scope == "" {
		m.scope = rand.Text()
	}
	result := domain.TerminalSnapshot{Revision: m.scope + "-" + w.ID + "-" + strconv.FormatUint(m.version, 10)}
	if after == result.Revision {
		return result
	}
	result.Items = []domain.CommandActivity{}
	for _, entry := range m.entries {
		if entry.workspace == w || w.ID == "" && entry.workspace.HostID == w.HostID {
			item := entry.meta
			item.Output = strings.ToValidUTF8(string(entry.output), "�")
			result.Items = append(result.Items, item)
		}
	}
	return result
}

func (s *browserFiles) observeCommand(ctx context.Context, w domain.Workspace, command string, limit int64) ([]byte, bool, error) {
	entry := s.monitor.begin(w, command)
	data, cut, err := runCommand(ctx, s.link.client, command, limit, entry)
	code := 0
	var exit *gossh.ExitError
	if errors.As(err, &exit) {
		code = exit.ExitStatus()
	}
	if err == nil || exit != nil {
		entry.finish(&code)
	} else {
		entry.finish(nil)
	}
	return data, cut, err
}

func (e *commandActivity) finish(code *int) {
	e.monitor.mu.Lock()
	defer e.monitor.mu.Unlock()
	e.meta.ExitCode = code
	e.meta.Finished = true
	e.monitor.version++
}
