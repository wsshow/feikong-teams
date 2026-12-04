package remote

import (
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
)

// ServiceDecision 指定本次远程服务操作的处理方式。
type ServiceDecision string

// 服务规则按直接执行、当次审批和管理员手动操作依次收紧。
const (
	ServiceDirect  ServiceDecision = "direct"
	ServiceConfirm ServiceDecision = "confirm"
	ServiceManual  ServiceDecision = "manual"
)

// ServiceRule 按服务器 ID、服务名和动作收紧默认权限。
type ServiceRule struct {
	Host     string          `json:"host" toml:"host"`
	Unit     string          `json:"unit" toml:"unit"`
	Action   string          `json:"action" toml:"action"`
	Decision ServiceDecision `json:"decision" toml:"decision"`
}

var ruleHost = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
var ruleUnit = regexp.MustCompile(`^[A-Za-z0-9*@_.-]{1,128}$`)

// ValidateServiceRules 在配置发布前验证规则，匹配语法仅支持星号通配。
func ValidateServiceRules(rules []ServiceRule) error {
	for i, r := range rules {
		switch {
		case r.Host != "*" && !ruleHost.MatchString(r.Host):
			return fmt.Errorf("remote service rule %d: invalid host ID", i+1)
		case !ruleUnit.MatchString(r.Unit) || !strings.Contains(r.Unit, "*") && !serviceUnit.MatchString(r.Unit):
			return fmt.Errorf("remote service rule %d: expected a service name or wildcard pattern", i+1)
		case r.Action != "*" && r.Action != "signal" && !slices.Contains(ServiceActions(), r.Action):
			return fmt.Errorf("remote service rule %d: unknown action", i+1)
		case r.Decision != ServiceConfirm && r.Decision != ServiceManual:
			return fmt.Errorf("remote service rule %d: expected confirm or manual", i+1)
		}
	}
	return nil
}

// 这些服务的启动或重载可能直接影响管理员与目标主机的连接。
func accessService(unit string) bool {
	switch unit {
	case "ssh.service", "sshd.service", "NetworkManager.service", "systemd-networkd.service", "networking.service", "nftables.service", "firewalld.service", "iptables.service", "ip6tables.service":
		return true
	}
	return false
}

// DecideService 根据规范服务名和请求时使用的别名匹配规则；多条匹配时取最严格的结果。
func DecideService(rules []ServiceRule, host, requested, canonical, action string) ServiceDecision {
	if OperatorPowerUnit(requested) || OperatorPowerUnit(canonical) {
		return ServiceManual
	}
	decision := ServiceConfirm
	if (action == "start" || action == "reload") && !accessService(requested) && !accessService(canonical) {
		decision = ServiceDirect
	}
	if strings.HasPrefix(action, "signal-") {
		action = "signal"
	}
	for _, rule := range rules {
		if rule.Host != "*" && rule.Host != host || rule.Action != "*" && rule.Action != action {
			continue
		}
		match, _ := path.Match(rule.Unit, canonical)
		alias, _ := path.Match(rule.Unit, requested)
		if !match && !alias {
			continue
		}
		if rule.Decision == ServiceManual {
			return ServiceManual
		}
		decision = ServiceConfirm
	}
	return decision
}
