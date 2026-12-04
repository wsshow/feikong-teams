package remote

import (
	"regexp"
	"slices"
	"strings"
)

// DiagnosticCommands 返回可以在已连接服务器上直接执行的只读命令。
func DiagnosticCommands() []string {
	return []string{"uptime", "whoami", "hostname", "uname -srm", "date -u", "df -Pk", "free -m", "ps -e -o pid=,comm=", "systemctl list-units --type=service --all --no-pager --no-legend --plain"}
}

// ManagedCommand 保存服务端构造的命令。零值不可执行。
type ManagedCommand struct{ line string }

// ServiceQueries 返回接受一个具体服务名的只读 systemctl 查询。
func ServiceQueries() []string { return []string{"is-active", "is-enabled", "is-failed"} }

// DiagnosticCommand 从固定命令或一个明确的服务状态查询构造诊断命令。
func DiagnosticCommand(name string) (ManagedCommand, bool) {
	if slices.Contains(DiagnosticCommands(), name) {
		return ManagedCommand{line: name}, true
	}
	parts := strings.Fields(name)
	if len(parts) == 3 && parts[0] == "systemctl" && slices.Contains(ServiceQueries(), parts[1]) && serviceUnit.MatchString(parts[2]) {
		return ManagedCommand{line: "systemctl --no-pager " + parts[1] + " -- " + parts[2]}, true
	}
	return ManagedCommand{}, false
}

// SharedShellCommand 仅为整机交互终端构建命令，路径作为单个字面参数传递。
func SharedShellCommand(name string) (ManagedCommand, bool) {
	switch name {
	case "pwd", "ls", "ls -la":
		return ManagedCommand{line: name}, true
	}
	if path, ok := strings.CutPrefix(name, "cd "); ok {
		if len(path) > 4096 || !terminalDirectory.MatchString(path) {
			return ManagedCommand{}, false
		}
		return ManagedCommand{line: "cd -- " + path}, true
	}
	return DiagnosticCommand(name)
}

var terminalDirectory = regexp.MustCompile(`^[\pL\pN._/+ -]+$`)

var serviceUnit = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_@.-]{0,119}\.service$`)

// OperatorPowerUnit 标记系统提供的整机电源和睡眠单元。
func OperatorPowerUnit(unit string) bool {
	switch unit {
	case "halt.service", "poweroff.service", "reboot.service", "shutdown.service", "kexec.service", "systemd-poweroff.service", "systemd-halt.service", "systemd-reboot.service", "systemd-kexec.service", "systemd-soft-reboot.service", "systemd-exit.service", "systemd-suspend.service", "systemd-hibernate.service", "systemd-hybrid-sleep.service", "systemd-suspend-then-hibernate.service":
		return true
	}
	return false
}

// ServiceIdentityCommand 通过 systemd 查询具体服务的规范名称。
func ServiceIdentityCommand(unit string) (ManagedCommand, bool) {
	if !serviceUnit.MatchString(unit) || strings.HasSuffix(unit, "@.service") {
		return ManagedCommand{}, false
	}
	return ManagedCommand{line: "systemctl --no-pager show --property=Id --value -- " + unit}, true
}

// ServiceActions 返回可对单个 systemd 单元执行的管理动作。
func ServiceActions() []string {
	return []string{"start", "stop", "restart", "reload", "try-restart"}
}

// ServiceCommand 为单个 systemd 服务构造受支持的管理请求。
func ServiceCommand(action, unit string) (ManagedCommand, bool) {
	if !serviceUnit.MatchString(unit) || strings.HasSuffix(unit, "@.service") || OperatorPowerUnit(unit) || !slices.Contains(ServiceActions(), action) {
		return ManagedCommand{}, false
	}
	return ManagedCommand{line: "systemctl --no-ask-password --no-pager " + action + " -- " + unit}, true
}

// ServiceSignal 为指定 systemd 服务的主进程构造信号请求，由服务管理器定位当前进程。
func ServiceSignal(unit, signal string) (ManagedCommand, bool) {
	if !serviceUnit.MatchString(unit) || strings.HasSuffix(unit, "@.service") || OperatorPowerUnit(unit) || !slices.Contains([]string{"HUP", "TERM", "USR1", "USR2"}, signal) {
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
