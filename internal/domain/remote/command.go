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

// ServiceCommand 为单个 systemd 服务构造重载或条件重启请求。
func ServiceCommand(action, unit string) (ManagedCommand, bool) {
	if !serviceUnit.MatchString(unit) || (action != "reload" && action != "try-restart") {
		return ManagedCommand{}, false
	}
	return ManagedCommand{line: "systemctl --no-ask-password --no-pager " + action + " -- " + unit}, true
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
