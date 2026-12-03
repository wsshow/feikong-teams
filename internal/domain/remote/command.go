package remote

import (
	"regexp"
	"slices"
)

// DiagnosticCommands 返回可以在已连接服务器上直接执行的只读命令。
func DiagnosticCommands() []string {
	return []string{"uptime", "whoami", "hostname", "uname -srm", "date -u", "df -Pk", "free -m", "ps -e -o pid=,comm=", "systemctl list-units --type=service --all --no-pager --no-legend --plain"}
}

// ManagedCommand 保存服务端构造的命令。零值不可执行。
type ManagedCommand struct{ line string }

// DiagnosticCommand 只接受目录中完整匹配的诊断命令。
func DiagnosticCommand(name string) (ManagedCommand, bool) {
	if !slices.Contains(DiagnosticCommands(), name) {
		return ManagedCommand{}, false
	}
	return ManagedCommand{line: name}, true
}

var serviceUnit = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_@.-]{0,119}\.service$`)

// ServiceActions 返回可对单个 systemd 单元执行的管理动作。
func ServiceActions() []string {
	return []string{"start", "stop", "restart", "reload", "try-restart"}
}

// ServiceCommand 为单个 systemd 服务构造受支持的管理请求。
func ServiceCommand(action, unit string) (ManagedCommand, bool) {
	if !serviceUnit.MatchString(unit) || !slices.Contains(ServiceActions(), action) {
		return ManagedCommand{}, false
	}
	return ManagedCommand{line: "systemctl --no-ask-password --no-pager " + action + " -- " + unit}, true
}

// ServiceSignal 为指定 systemd 服务的主进程构造信号请求，由服务管理器定位当前进程。
func ServiceSignal(unit, signal string) (ManagedCommand, bool) {
	if !serviceUnit.MatchString(unit) || !slices.Contains([]string{"HUP", "TERM", "USR1", "USR2"}, signal) {
		return ManagedCommand{}, false
	}
	return ManagedCommand{line: "systemctl --no-ask-password --no-pager kill --kill-who=main --signal=" + signal + " -- " + unit}, true
}

// Line 返回发往 SSH exec 通道的完整命令。
func (c ManagedCommand) Line() string { return c.line }

// CommandResult 保存远程进程的退出状态和有界合并输出。
type CommandResult struct {
	OutputContinuation
	ExitCode  int    `json:"exit_code"`
	Output    string `json:"output"`
	Truncated bool   `json:"truncated"`
}

// CommandActivity 是浏览器连接中一次命令的有限实时快照。
type CommandActivity struct {
	ID        uint64 `json:"id"`
	Command   string `json:"command"`
	StartedAt int64  `json:"started_at"`
	Finished  bool   `json:"finished"`
	ExitCode  *int   `json:"exit_code,omitempty"`
	Output    string `json:"output"`
	Truncated bool   `json:"truncated,omitempty"`
}

// TerminalSnapshot 的版本绑定一次 SSH 登录；版本未变时 Items 为 nil。
type TerminalSnapshot struct {
	Revision string            `json:"revision"`
	Items    []CommandActivity `json:"items"`
}
