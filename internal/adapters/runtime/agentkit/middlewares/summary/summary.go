package summary

import (
	"context"
	kitruntime "fkteams/internal/adapters/runtime/agentkit"
	runtimeport "fkteams/internal/ports/runtime"
	"fkteams/internal/runtime/events"
	"fmt"

	"github.com/cloudwego/eino/adk"
	"github.com/cloudwego/eino/adk/middlewares/summarization"
	"github.com/cloudwego/eino/schema"
)

type Config struct {
	MaxTokensBeforeSummary int
	Model                  runtimeport.ChatModel
}

func New(ctx context.Context, cfg *Config) (runtimeport.AgentMiddleware, error) {
	if cfg == nil {
		return nil, fmt.Errorf("config is nil")
	}
	if cfg.Model == nil {
		return nil, fmt.Errorf("model is nil")
	}

	maxBefore := runtimeport.DefaultMaxTokensBeforeSummary
	if cfg.MaxTokensBeforeSummary > 0 {
		maxBefore = cfg.MaxTokensBeforeSummary
	}
	chatModel, err := kitruntime.AdaptChatModelForRunner(cfg.Model)
	if err != nil {
		return nil, err
	}

	handler, err := summarization.New(ctx, &summarization.Config{
		Model:         chatModel,
		GenModelInput: summaryModelInput,
		Trigger: &summarization.TriggerCondition{
			ContextTokens: maxBefore,
		},
		Callback: func(ctx context.Context, _ adk.ChatModelAgentState, after adk.ChatModelAgentState) error {
			return handleSummaryCallback(ctx, after)
		},
	})
	if err != nil {
		return nil, err
	}
	return kitruntime.WrapAgentMiddleware("summary", handler), nil
}

// 沿用 Eino 的摘要指令与对话窗口，只补充多智能体会话的归属要求。
func summaryModelInput(_ context.Context, system, task *schema.Message, history []*schema.Message) ([]*schema.Message, error) {
	for len(history) > 0 && history[0] != nil && history[0].Role == schema.System {
		history = history[1:]
	}
	instruction := *task
	instruction.Content += "\n涉及不同智能体的能力、结论或未完成工作时，保留相应的发言者名称。"
	input := make([]*schema.Message, 0, len(history)+2)
	input = append(input, system)
	input = append(input, history...)
	return append(input, &instruction), nil
}

func handleSummaryCallback(ctx context.Context, after adk.ChatModelAgentState) error {
	summaryText := latestSummaryText(after.Messages)
	if cb, ok := runtimeport.SummaryPersistCallbackFromContext(ctx); ok {
		cb(summaryText)
	}
	_ = events.DispatchEvent(ctx, events.Event{
		Type:      events.EventSystemNotice,
		AgentName: "系统",
		Content:   "对话上下文已压缩，旧消息已被总结摘要替代",
		Detail:    summaryText,
		Notice: &events.NoticePayload{
			Level:   "info",
			Code:    "context_compress",
			Message: "对话上下文已压缩，旧消息已被总结摘要替代",
		},
	})
	return nil
}

func latestSummaryText(messages []*schema.Message) string {
	if len(messages) == 0 {
		return ""
	}
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i] != nil && messages[i].Content != "" {
			return messages[i].Content
		}
	}
	return ""
}
