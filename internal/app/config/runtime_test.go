package config

import (
	"fkteams/internal/runtime/env"
	"testing"
)

func TestRuntimeWebOverridesRoundTrip(t *testing.T) {
	resetConfigForTest(t)
	defer globalConfig.Store(nil)
	t.Setenv(env.ProxyURL, "http://localhost:8080")
	t.Setenv(env.MaxIterations, "3")
	t.Setenv(env.MaxTokensBeforeSummary, "8000")
	t.Setenv(env.DebugContext, "1")
	if ProxyAddress() != "http://localhost:8080" || AgentIterations() != 3 || SummaryTokenLimit() != 8000 || !ContextDebugEnabled() {
		t.Fatal("lost environment fallback")
	}
	cfg := &Config{Runtime: RuntimeSettings{ProxyURL: "http://localhost:8081", MaxIterations: new(0), SummaryTokens: new(9000), DebugContext: new(false)}}
	if err := Save(cfg); err != nil {
		t.Fatal(err)
	}
	*cfg.Runtime.SummaryTokens = 1
	if SummaryTokenLimit() != 9000 {
		t.Fatal("shared caller state")
	}
	if err := Reload(); err != nil {
		t.Fatal(err)
	}
	if ProxyAddress() != "http://localhost:8081" || AgentIterations() != 1<<31-1 || SummaryTokenLimit() != 9000 || ContextDebugEnabled() {
		t.Fatal("lost explicit values after reload")
	}
	for _, bad := range []RuntimeSettings{{ProxyURL: "file:///tmp"}, {SummaryTokens: new(0)}, {MaxIterations: new(-2)}} {
		if err := Save(&Config{Runtime: bad}); err == nil {
			t.Fatal("accepted invalid settings")
		}
	}
	if err := Save(&Config{}); err != nil {
		t.Fatal(err)
	}
	if AgentIterations() != 3 || ProxyAddress() != "http://localhost:8080" {
		t.Fatal("clearing override did not restore environment fallback")
	}
}

func TestExplicitlyEmptyDeepToolsSurviveSaveAndReload(t *testing.T) {
	resetConfigForTest(t)
	defer globalConfig.Store(nil)
	cfg := &Config{}
	if err := Save(cfg); err != nil {
		t.Fatal(err)
	}
	if err := Reload(); err != nil {
		t.Fatal(err)
	}
	if tools := Get().Deep.WithDefaults().ExtraTools; tools == nil || len(*tools) == 0 {
		t.Fatal("unspecified tools lost defaults")
	}
	cfg.Deep.ExtraTools = &[]string{}
	if err := Save(cfg); err != nil {
		t.Fatal(err)
	}
	if err := Reload(); err != nil {
		t.Fatal(err)
	}
	if tools := Get().Deep.WithDefaults().ExtraTools; tools == nil || len(*tools) != 0 {
		t.Fatal("explicit empty tools restored defaults")
	}
}
