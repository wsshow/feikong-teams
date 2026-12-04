package agentkit

import (
	"context"
	"regexp"
	"slices"

	runtimeport "fkteams/internal/ports/runtime"
	"github.com/cloudwego/eino/components"
	"github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"
)

// AuthorFormat 表示供应商请求表达助手作者的方式。
type AuthorFormat int

const (
	// AuthorNameField 使用协议的参与者名称字段。
	AuthorNameField AuthorFormat = iota
	// AuthorTextLabel 在协议缺少名称字段时标记连续发言的第一条文本。
	AuthorTextLabel
)

var participantName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// WrapProviderModel 在实际请求边界编码作者，历史、摘要输入源和重试均使用原消息。
func WrapProviderModel(inner model.ToolCallingChatModel, format AuthorFormat) runtimeport.ChatModel {
	return WrapChatModel(&authorModel{inner: inner, format: format})
}

type authorModel struct {
	inner  model.ToolCallingChatModel
	format AuthorFormat
}

func (m *authorModel) GetType() string {
	name, _ := components.GetType(m.inner)
	return name
}

func (m *authorModel) IsCallbacksEnabled() bool { return components.IsCallbacksEnabled(m.inner) }

func (m *authorModel) WithTools(tools []*schema.ToolInfo) (model.ToolCallingChatModel, error) {
	next, err := m.inner.WithTools(tools)
	if err != nil {
		return nil, err
	}
	return &authorModel{inner: next, format: m.format}, nil
}

func (m *authorModel) Generate(ctx context.Context, input []*schema.Message, opts ...model.Option) (*schema.Message, error) {
	return m.inner.Generate(ctx, m.format.messages(input), opts...)
}

func (m *authorModel) Stream(ctx context.Context, input []*schema.Message, opts ...model.Option) (*schema.StreamReader[*schema.Message], error) {
	return m.inner.Stream(ctx, m.format.messages(input), opts...)
}

func (format AuthorFormat) messages(input []*schema.Message) []*schema.Message {
	var result []*schema.Message
	lastAuthor := ""
	for i, msg := range input {
		if msg == nil || msg.Role != schema.Assistant {
			continue
		}
		name := msg.Name
		if name == "" || (format == AuthorNameField && participantName.MatchString(name)) {
			lastAuthor = name
			continue
		}
		if result == nil {
			result = slices.Clone(input)
		}
		copy := *msg
		copy.Name = ""
		result[i] = &copy
		if name != lastAuthor {
			lastAuthor = ""
			if prefixAssistantText(&copy, "【"+name+"】\n") {
				lastAuthor = name
			}
		}
	}
	if result == nil {
		return input
	}
	return result
}

// 署名独立于原有多模态分块，保留分块上的供应商元数据与签名。
func prefixAssistantText(msg *schema.Message, prefix string) bool {
	if len(msg.AssistantGenMultiContent) > 0 {
		for _, part := range msg.AssistantGenMultiContent {
			if part.Type == schema.ChatMessagePartTypeText && part.Text != "" {
				msg.AssistantGenMultiContent = append([]schema.MessageOutputPart{{Type: schema.ChatMessagePartTypeText, Text: prefix}}, msg.AssistantGenMultiContent...)
				return true
			}
		}
		return false
	}
	if msg.Content == "" {
		return false
	}
	// 部分供应商把单段文本的签名放在消息元数据中，原文与签名须一起回传。
	if _, signed := msg.Extra["gemini_thought_signature"]; signed {
		msg.AssistantGenMultiContent = []schema.MessageOutputPart{
			{Type: schema.ChatMessagePartTypeText, Text: prefix},
			{Type: schema.ChatMessagePartTypeText, Text: msg.Content, Extra: msg.Extra},
		}
	} else {
		msg.Content = prefix + msg.Content
	}
	return true
}
