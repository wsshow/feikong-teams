package bootstrap_test

import (
	"context"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	agents "fkteams/internal/app/agent/catalog"
	agentscommon "fkteams/internal/app/agent/catalog/common"
	"fkteams/internal/app/config"
	"fkteams/internal/bootstrap"
	bootstrapruntimes "fkteams/internal/bootstrap/runtimes"
	domainevent "fkteams/internal/domain/event"
	domainmessage "fkteams/internal/domain/message"
	runtimeport "fkteams/internal/ports/runtime"
	checkpointmemory "fkteams/internal/runtime/checkpoint"
	modelregistry "fkteams/internal/runtime/model"
	"fkteams/internal/testmodel"
)

func TestDefinitionRunsWithInjectedTestModel(t *testing.T) {
	defaults, err := bootstrapruntimes.NewDefaults()
	if err != nil {
		t.Fatalf("runtime engine: %v", err)
	}
	engine := defaults.Runtime
	ctx := runtimeport.WithRuntime(context.Background(), engine)
	cm := testmodel.New().EnqueueStream(testmodel.AssistantMessage("builder-ok"))

	agent, err := agentscommon.BuildAgent(ctx, agentscommon.Definition{
		Name:        "builder_test",
		Description: "builder test agent",
		Instruction: "you are a {role}",
		Profile:     agentscommon.ProfileWorkspace,
		Model:       cm,
		TemplateVars: map[string]any{
			"role": "tester",
		},
	})
	if err != nil {
		t.Fatalf("build agent: %v", err)
	}

	runner, err := engine.NewRunner(ctx, runtimeport.RunnerConfig{
		Agent:           agent,
		EnableStreaming: true,
		CheckpointStore: checkpointmemory.NewMemoryStore(),
	})
	if err != nil {
		t.Fatalf("create runner: %v", err)
	}
	var events []domainevent.Event
	_, err = runner.Run(ctx, domainmessage.TurnInput{
		Message: domainmessage.Message{Role: domainmessage.RoleUser, Content: "ping"},
	}, runtimeport.RunOptions{
		RunID: "builder-test",
		Sink: func(event domainevent.Event) error {
			events = append(events, event)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("run agent: %v", err)
	}
	if len(events) == 0 {
		t.Fatal("expected at least one event")
	}

	calls := cm.StreamCalls()
	if len(calls) == 0 {
		t.Fatal("expected model calls")
	}
	input := calls[0].Input
	if len(input) < 3 {
		t.Fatalf("expected system, user and injected context messages, got %#v", input)
	}
	if input[0].Role != domainmessage.RoleSystem || !strings.Contains(input[0].Content, "you are a tester") {
		t.Fatalf("expected formatted system prompt, got %#v", input[0])
	}
	if input[len(input)-2].Role != domainmessage.RoleUser || input[len(input)-2].Content != "ping" {
		t.Fatalf("expected user message before dynamic context, got %#v", input)
	}
	assertInjectedContext(t, input[len(input)-1])
}

func assertInjectedContext(t *testing.T, msg domainmessage.Message) {
	t.Helper()

	if msg.Role != domainmessage.RoleUser {
		t.Fatalf("expected injected context to be user message, got %s", msg.Role)
	}
	for _, want := range []string{"<system-reminder>", "当前时间", "工作目录"} {
		if !strings.Contains(msg.Content, want) {
			t.Fatalf("expected injected context to contain %q, got %q", want, msg.Content)
		}
	}
}

func TestConfiguredAgentRendersLocalEnvironmentOnce(t *testing.T) {
	root := filepath.Join(t.TempDir(), "{os_arch}")
	t.Setenv("FEIKONG_APP_DIR", root)
	const template = "系统 {os_type}/{os_arch}，目录 {workspace_dir}，字面量 {other}"
	previous := config.Snapshot()
	cfg := config.Snapshot()
	cfg.Models = append(cfg.Models, config.ModelConfig{ID: "prompt_test_model", Provider: "openai", Model: "test"})
	cfg.Agents.Items = append(cfg.Agents.Items, config.AgentConfig{ID: "prompt_test", Name: "模板测试", Prompt: template, ModelID: "prompt_test_model", Enabled: true})
	if err := config.Save(cfg); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := config.Save(previous); err != nil {
			t.Error(err)
		}
	})
	deps, err := bootstrap.NewExecutionDependencies()
	if err != nil {
		t.Fatal(err)
	}
	model := testmodel.New().EnqueueStream(testmodel.AssistantMessage("ok"))
	deps.ModelRegistry.Register(modelregistry.OpenAI, func(context.Context, *modelregistry.Config) (runtimeport.ChatModel, error) {
		return model, nil
	})
	ctx := deps.Context(t.Context())
	info, err := agents.AgentByName(ctx, "prompt_test")
	if err != nil || info == nil || info.Prompt != template {
		t.Fatalf("expected original template in catalog, err = %v", err)
	}
	agent, err := info.Creator(ctx)
	if err != nil {
		t.Fatal(err)
	}
	runner, err := deps.Runtime.NewRunner(ctx, runtimeport.RunnerConfig{Agent: agent, EnableStreaming: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Run(ctx, domainmessage.TurnInput{Message: testmodel.UserMessage("ping")}, runtimeport.RunOptions{RunID: "prompt-test"}); err != nil {
		t.Fatal(err)
	}
	calls := model.StreamCalls()
	if len(calls) != 1 || len(calls[0].Input) == 0 {
		t.Fatal("expected a model request")
	}
	input := calls[0].Input
	dir := filepath.Join(root, "workspace")
	want := "系统 " + runtime.GOOS + "/" + runtime.GOARCH + "，目录 " + dir + "，字面量 {other}"
	if !strings.Contains(input[0].Content, want) || !strings.Contains(input[len(input)-1].Content, "工作目录："+dir+"\n") {
		t.Fatal("model received inconsistent local environment")
	}
}
