package remote

import (
	"context"
	"errors"
	d "fkteams/internal/domain/remote"
	"io"
)

// Shell 表示已认证连接上的一个独立交互通道。
type Shell interface {
	io.WriteCloser
	Resize(cols, rows int) error
	Wait() error
	Ready() bool
	Integrated() bool
	RunApproved(context.Context, d.Workspace, string) (*d.CommandResult, error)
}

// ShellOpener 为管理员创建交互终端，命令工具不持有此接口。
type ShellOpener interface {
	OpenShell(context.Context, io.Writer, int, int) (Shell, string, error)
}

// ErrTerminalBusy 表示当前 PTY 尚未回到可接管的空提示符。
var ErrTerminalBusy = errors.New("terminal is not at an empty integrated prompt")

// ErrUnsafeTerminalCommand 表示 SSH 端拒绝派发有风险的命令。
var ErrUnsafeTerminalCommand = errors.New("unsafe terminal command")
