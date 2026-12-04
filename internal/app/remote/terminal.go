package remote

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"fkteams/internal/domain/event"
	d "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
)

const terminalBufferSize = 256 << 10

// TerminalInfo 描述一个浏览器租约内的交互终端。
type TerminalInfo struct {
	Proposal   *TerminalProposal `json:"proposal,omitempty"`
	Ready      bool              `json:"ready"`
	Integrated bool              `json:"integrated"`
	Name       string            `json:"name"`
	ID         string            `json:"id"`
	Host       string            `json:"host"`
	User       string            `json:"user"`
	Started    int64             `json:"started"`
	Ended      bool              `json:"ended"`
	Control    string            `json:"control,omitempty"`
	Task       string            `json:"task,omitempty"`
	LastTask   string            `json:"last_task,omitempty"`
}

// Terminal 持有单个远端 Shell 及断线续接使用的有界输出。
type Terminal struct {
	mu             sync.Mutex
	input          sync.Mutex
	info           TerminalInfo
	shell          port.Shell
	changed        chan struct{}
	data           []byte
	end            int64
	decision       chan bool
	cancelTask     context.CancelFunc
	taskGeneration uint64
}

func (t *Terminal) notify() { close(t.changed); t.changed = make(chan struct{}) }

// Info 返回可并发读取的状态快照。
func (t *Terminal) Info() TerminalInfo { t.mu.Lock(); defer t.mu.Unlock(); return t.infoLocked() }

func (t *Terminal) infoLocked() TerminalInfo {
	info := t.info
	if t.shell != nil {
		info.Integrated = t.shell.Integrated()
		info.Ready = !info.Ended && t.shell.Ready()
	}
	return info
}

// Write 接收 SSH 通道的输出并唤醒订阅者。
func (t *Terminal) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := len(p)
	t.end += int64(n)
	if n >= terminalBufferSize {
		t.data = append(t.data[:0], p[n-terminalBufferSize:]...)
	} else {
		t.data = append(t.data, p...)
		if len(t.data) > terminalBufferSize {
			t.data = t.data[len(t.data)-terminalBufferSize:]
		}
	}
	t.notify()
	return n, nil
}

// ReadAfter 返回游标之后的输出与实际起点，供订阅者识别回放缺口。
func (t *Terminal) ReadAfter(offset int64) (TerminalInfo, int64, []byte, <-chan struct{}) {
	t.mu.Lock()
	defer t.mu.Unlock()
	start := t.end - int64(len(t.data))
	offset = max(start, min(offset, t.end))
	return t.infoLocked(), offset, bytes.Clone(t.data[offset-start:]), t.changed
}

// Send 只将管理员的输入发送到当前存活且由管理员控制的通道。
func (t *Terminal) Send(data []byte) error {
	t.input.Lock()
	defer t.input.Unlock()
	t.mu.Lock()
	shell, allowed := t.shell, !t.info.Ended && t.info.Control == "" && t.info.Task == ""
	t.mu.Unlock()
	if !allowed || shell == nil {
		return port.ErrDenied
	}
	_, err := shell.Write(data)
	t.mu.Lock()
	t.notify()
	t.mu.Unlock()
	return err
}

// SetAssistantControl 在同一输入锁内切换控制权，过期页面不能修改后续接管。
func (t *Terminal) SetAssistantControl(assistant bool, control string) error {
	t.input.Lock()
	defer t.input.Unlock()
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.info.Ended || t.shell == nil || t.info.Control != control {
		return port.ErrDenied
	}
	if assistant {
		if t.info.Task != "" || !t.shell.Ready() {
			return port.ErrTerminalBusy
		}
		if t.info.Control == "" {
			t.info.Control = rand.Text()
		}
	} else {
		t.clearProposalLocked()
		t.info.Control = ""
		if t.cancelTask != nil {
			t.cancelTask()
		}
	}
	t.notify()
	return nil
}

// Resize 更新远端伪终端的行列数。
func (t *Terminal) Resize(cols, rows int) error {
	if cols < 2 || cols > 1000 || rows < 1 || rows > 500 {
		return errors.New("invalid terminal dimensions")
	}
	t.mu.Lock()
	shell := t.shell
	t.mu.Unlock()
	if shell == nil {
		return io.ErrClosedPipe
	}
	return shell.Resize(cols, rows)
}

func (t *Terminal) finish() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cancelTask != nil {
		t.cancelTask()
		t.cancelTask = nil
	}
	t.clearProposalLocked()
	t.info.Control = ""
	t.info.Ended = true
	t.info.Task = ""
	t.notify()
}

// Wait 等候远端退出并归还控制权。
func (t *Terminal) Wait() { _ = t.shell.Wait(); t.finish() }

// Close 结束此终端及其绑定任务，其他终端继续运行。
func (t *Terminal) Close() {
	t.finish()
	t.mu.Lock()
	shell := t.shell
	t.mu.Unlock()
	if shell != nil {
		_ = shell.Close()
	}
}

// OpenTerminal 仅为当前浏览器所有者在直接连接上创建独立 Shell。
func (c *Catalog) OpenTerminal(ctx context.Context, host string) (*Terminal, error) {
	user := port.AdminAuditActor(ctx)
	c.mu.Lock()
	_, lease, err := c.connectedHostTarget(ctx, host, []d.Principal{user}, true)
	if err != nil {
		c.mu.Unlock()
		return nil, err
	}
	opener, ok := lease.files.(port.ShellOpener)
	if !ok {
		c.mu.Unlock()
		return nil, ErrConnectFirst
	}
	if len(lease.terminals) >= 16 {
		c.mu.Unlock()
		return nil, ErrReadCapacity
	}
	lease.terminalCount++
	t := &Terminal{info: TerminalInfo{Name: "Shell " + strconv.FormatUint(lease.terminalCount, 10), ID: rand.Text(), Host: host, Started: time.Now().UnixMilli()}, changed: make(chan struct{})}
	if lease.terminals == nil {
		lease.terminals = make(map[string]*Terminal)
	}
	lease.terminals[t.info.ID] = t
	c.mu.Unlock()
	err = c.store.RecordAudit(ctx, d.AuditEntry{Action: event.ActionRemoteTerminalOpen, Resource: "host:" + host, Actors: []d.Principal{user}, Outcome: "opening"})
	var shell port.Shell
	var login string
	if err == nil {
		shell, login, err = opener.OpenShell(ctx, t, 80, 24)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	t.mu.Lock()
	defer t.mu.Unlock()
	scope, _ := ctx.Value(browserScopeKey{}).(string)
	if err == nil && (ctx.Err() != nil || c.browsers[browserKey{scope, host}] != lease || lease.terminals[t.info.ID] != t) {
		err = port.ErrDenied
	}
	if err != nil {
		delete(lease.terminals, t.info.ID)
		if shell != nil {
			_ = shell.Close()
		}
		return nil, err
	}
	t.shell = shell
	t.info.User = login
	return t, nil
}

// Terminals 返回此浏览器可恢复的终端。
func (c *Catalog) Terminals(ctx context.Context) []TerminalInfo {
	scope, _ := ctx.Value(browserScopeKey{}).(string)
	c.mu.Lock()
	defer c.mu.Unlock()
	list := []TerminalInfo{}
	for key, lease := range c.browsers {
		if key.scope != scope || scope == "" {
			continue
		}
		if _, _, err := c.connectedHostTarget(ctx, key.host, []d.Principal{port.AdminAuditActor(ctx)}, false); err != nil {
			continue
		}
		for _, t := range lease.terminals {
			info := t.Info()
			if info.User != "" {
				list = append(list, info)
			}
		}
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Started < list[j].Started })
	return list
}

// BrowserTerminal 逐次验证浏览器、主机和原始租约，再访问终端。
func (c *Catalog) BrowserTerminal(ctx context.Context, host, id string, touch bool) (*Terminal, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, lease, err := c.connectedHostTarget(ctx, host, []d.Principal{port.AdminAuditActor(ctx)}, touch)
	if err != nil {
		return nil, err
	}
	t := lease.terminals[id]
	if t == nil || t.Info().User == "" {
		return nil, port.ErrDenied
	}
	return t, nil
}

// RemoveTerminal 释放指定终端及其回放缓冲。
func (c *Catalog) RemoveTerminal(ctx context.Context, host, id string) error {
	c.mu.Lock()
	_, lease, err := c.connectedHostTarget(ctx, host, []d.Principal{port.AdminAuditActor(ctx)}, false)
	if err != nil {
		c.mu.Unlock()
		return err
	}
	t := lease.terminals[id]
	delete(lease.terminals, id)
	c.mu.Unlock()
	if t != nil {
		t.Close()
	}
	return nil
}

// BindTerminalTask 将一次远程助手任务固定到该终端的原始主机租约。
func (c *Catalog) BindTerminalTask(ctx context.Context, host, id, control, task string, cancel context.CancelFunc) (context.Context, func(), error) {
	return c.bindTerminalTask(ctx, host, id, control, task, cancel, false)
}

// ResumeTerminalTask 只在原终端、原控制权和会话匹配时恢复之前的任务。
func (c *Catalog) ResumeTerminalTask(ctx context.Context, host, id, control, task string, cancel context.CancelFunc) (context.Context, func(), error) {
	return c.bindTerminalTask(ctx, host, id, control, task, cancel, true)
}

func (c *Catalog) bindTerminalTask(ctx context.Context, host, id, control, task string, cancel context.CancelFunc, resume bool) (context.Context, func(), error) {
	a, ok := ctx.Value(callerKey{}).(callerAccess)
	scope, _ := ctx.Value(browserScopeKey{}).(string)
	key := browserKey{scope, host}
	if !ok || a.catalog != c || a.agent != "remote" || !a.editOwner || !a.valid() {
		return ctx, nil, port.ErrDenied
	}
	c.mu.Lock()
	lease := c.browsers[key]
	var t *Terminal
	if lease != nil && lease == a.connections[key] && time.Since(lease.touched) < browserIdle {
		t = lease.terminals[id]
	}
	c.mu.Unlock()
	if t == nil {
		return ctx, nil, port.ErrDenied
	}
	t.input.Lock()
	defer t.input.Unlock()
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.info.Ended || t.shell == nil || t.info.Control != control || t.info.Task != "" || ctx.Err() != nil {
		return ctx, nil, port.ErrDenied
	}
	if resume && (control == "" || task == "" || t.info.LastTask != task) {
		return ctx, nil, port.ErrDenied
	}
	if !t.shell.Ready() {
		return ctx, nil, port.ErrTerminalBusy
	}
	t.info.Task = task
	t.info.LastTask = task
	t.cancelTask = cancel
	t.taskGeneration++
	generation := t.taskGeneration
	t.notify()
	a.connections = map[browserKey]*browserLease{key: lease}
	a.terminal = t
	a.terminalTaskID = task
	a.jobs = nil
	valid := a.valid
	a.valid = func() bool { return ctx.Err() == nil && valid() }
	release := func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.info.Task == task && t.taskGeneration == generation {
			t.clearProposalLocked()
			t.info.Task = ""
			t.cancelTask = nil
			t.notify()
		}
	}
	stop := context.AfterFunc(ctx, release)
	return context.WithValue(ctx, callerKey{}, a), func() { stop(); release() }, nil
}

// Rename 保存终端标签，供所有已连接的界面同步显示。
func (t *Terminal) Rename(name string) error {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 32 || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return errors.New("invalid terminal name")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.info.Name = name
	t.notify()
	return nil
}
