package ssh

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"time"

	domain "fkteams/internal/domain/remote"
	gossh "golang.org/x/crypto/ssh"
)

// 每个登录连接独享回放；只在内存保存最近 32 条命令的前 8 KiB。
type commandMonitor struct {
	mu      sync.Mutex
	next    uint64
	entries []*commandActivity
}

type commandActivity struct {
	workspace domain.Workspace
	meta      domain.CommandActivity
	output    limitedSSHOutput
}

func (m *commandMonitor) begin(w domain.Workspace, command string) *commandActivity {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.next++
	record := &commandActivity{workspace: w, meta: domain.CommandActivity{ID: m.next, Command: command, StartedAt: time.Now().UnixMilli()}, output: limitedSSHOutput{remaining: 8192}}
	if len(m.entries) == 32 {
		m.entries = append(m.entries[:0], m.entries[1:]...)
	}
	m.entries = append(m.entries, record)
	return record
}

func (s *browserFiles) CommandActivity(w domain.Workspace) []domain.CommandActivity {
	m := &s.monitor
	m.mu.Lock()
	defer m.mu.Unlock()
	result := []domain.CommandActivity{}
	for _, entry := range m.entries {
		if entry.workspace == w {
			item := entry.meta
			data, cut := entry.output.result()
			item.Output = string(bytes.ToValidUTF8(data, []byte("�")))
			item.Truncated = cut
			result = append(result, item)
		}
	}
	return result
}

func (s *browserFiles) observeCommand(ctx context.Context, w domain.Workspace, command string, limit int64) ([]byte, bool, error) {
	entry := s.monitor.begin(w, command)
	data, cut, err := runCommand(ctx, s.link.client, command, limit, &entry.output)
	s.monitor.mu.Lock()
	entry.meta.Finished = true
	code := 0
	var exit *gossh.ExitError
	if errors.As(err, &exit) {
		code = exit.ExitStatus()
	}
	if err == nil || exit != nil {
		entry.meta.ExitCode = &code
	}
	s.monitor.mu.Unlock()
	return data, cut, err
}
