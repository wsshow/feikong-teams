package config

import (
	"errors"
	domainremote "fkteams/internal/domain/remote"
	"net/url"
	"strconv"

	runtimeport "fkteams/internal/ports/runtime"
	"fkteams/internal/runtime/env"
	"fkteams/internal/runtime/retry"
)

// RuntimeSettings 允许通过配置覆盖环境变量中的运行参数，未指定时兼容旧部署。
type RuntimeSettings struct {
	ProxyURL      string `toml:"proxy_url,omitempty" json:"proxy_url,omitempty"`
	MaxIterations *int   `toml:"max_iterations,omitempty" json:"max_iterations,omitempty"`
	SummaryTokens *int   `toml:"summary_tokens,omitempty" json:"summary_tokens,omitempty"`
	DebugContext  *bool  `toml:"debug_context,omitempty" json:"debug_context,omitempty"`
}

// ProxyAddress 返回配置指定的代理或部署环境的代理。
func ProxyAddress() string {
	if value := Get().Runtime.ProxyURL; value != "" {
		return value
	}
	return env.Get(env.ProxyURL)
}

// AgentIterations 解析普通智能体迭代上限，零和负一表示不限。
func AgentIterations() int {
	if n := Get().Runtime.MaxIterations; n != nil {
		if *n <= 0 {
			return 1<<31 - 1
		}
		return *n
	}
	return retry.MaxIterations()
}

// SummaryTokenLimit 返回上下文压缩使用的 token 阈值。
func SummaryTokenLimit() int {
	if n := Get().Runtime.SummaryTokens; n != nil && *n > 0 {
		return *n
	}
	if n, err := strconv.Atoi(env.Get(env.MaxTokensBeforeSummary)); err == nil && n > 0 {
		return n
	}
	return runtimeport.DefaultMaxTokensBeforeSummary
}

// ContextDebugEnabled 返回上下文诊断开关。
func ContextDebugEnabled() bool {
	if v := Get().Runtime.DebugContext; v != nil {
		return *v
	}
	return env.Get(env.DebugContext) == "1"
}

// ValidateRuntime 校验可持久化的运行参数。
func (c *Config) ValidateRuntime() error {
	r := c.Runtime
	if r.ProxyURL != "" {
		u, err := url.Parse(r.ProxyURL)
		if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "socks5" && u.Scheme != "socks5h") {
			return errors.New("invalid proxy URL")
		}
	}
	if r.MaxIterations != nil && (*r.MaxIterations < -1 || *r.MaxIterations > 1<<31-1) {
		return errors.New("invalid agent iteration limit")
	}
	if r.SummaryTokens != nil && (*r.SummaryTokens < 1 || *r.SummaryTokens > 1<<31-1) {
		return errors.New("invalid summary token threshold")
	}
	return domainremote.ValidateServiceRules(c.Tools.Approval.RemoteServiceRules)
}
