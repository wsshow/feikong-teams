package agentkit

import (
	"bytes"
	"path/filepath"
	"reflect"
	"testing"

	eventlog "fkteams/internal/adapters/storage/file/history"
	appchat "fkteams/internal/app/chat"
	domainmessage "fkteams/internal/domain/message"
	"fkteams/internal/runtime/events"

	geminiModel "github.com/cloudwego/eino-ext/components/model/gemini"
	"github.com/cloudwego/eino/schema"
)

func TestToolMetadataSurvivesPersistedTurnHistory(t *testing.T) {
	signature := []byte("synthetic-thought-signature")
	input := &schema.Message{Role: schema.Assistant, ToolCalls: []schema.ToolCall{{
		ID: "call-1", Type: "function", Index: intPtr(0),
		Function: schema.FunctionCall{Name: "lookup", Arguments: `{}`},
		Extra: map[string]any{
			"gemini_thought_signature": signature,
			"provider":                 map[string]any{"parts": []any{map[string]any{"value": "original"}}},
		},
	}}}
	message := adaptMessageFromRunner(input)
	// SDK 后续修改分片时，已经交给应用的元数据必须保持独立。
	signature[0] = 'x'
	input.ToolCalls[0].Extra["provider"].(map[string]any)["parts"].([]any)[0].(map[string]any)["value"] = "changed"
	if got := message.ToolCalls[0].Extra["provider"].(map[string]any)["parts"].([]any)[0].(map[string]any)["value"]; got != "original" {
		t.Fatalf("metadata was aliased: %v", got)
	}
	dir := t.TempDir()
	recorder := eventlog.NewHistoryRecorder()
	recorder.SetSessionDir(dir)
	call := message.ToolCalls[0]
	recorder.RecordEvent(events.ToolCallStarted(events.ToolEvent{
		AgentName: "assistant", ToolCallID: call.ID, ToolCallRef: "tool_call:" + call.ID,
		ToolName: call.Function.Name, ToolArgs: call.Function.Arguments, ToolCall: &call,
	}))
	recorder.RecordEvent(events.ToolCallCompleted(events.ToolEvent{
		AgentName: "assistant", ToolCallID: call.ID, ToolCallRef: "tool_call:" + call.ID,
		ToolName: call.Function.Name, ToolResult: "result",
	}))
	recorder.FinalizeCurrent()
	if err := recorder.Flush(); err != nil {
		t.Fatal(err)
	}
	loaded := eventlog.NewHistoryRecorder()
	if err := loaded.LoadFromFile(filepath.Join(dir, eventlog.TranscriptFileName)); err != nil {
		t.Fatal(err)
	}
	for _, history := range []*eventlog.HistoryRecorder{recorder, loaded} {
		next := AdaptMessages(appchat.BuildTurnInput(history, "next").Context)
		if len(next) != 2 || len(next[0].ToolCalls) != 1 {
			t.Fatalf("restored messages = %#v", next)
		}
		got, ok := geminiModel.GetThoughtSignatureFromExtra(next[0].ToolCalls[0].Extra)
		if !ok || !bytes.Equal(got, []byte("synthetic-thought-signature")) {
			t.Fatalf("restored signature = %q, exists = %v", got, ok)
		}
		if !reflect.DeepEqual(next[0].ToolCalls[0].Extra["provider"], message.ToolCalls[0].Extra["provider"]) {
			t.Fatalf("nested provider metadata lost: %#v", next[0].ToolCalls[0].Extra)
		}
	}
}

func TestAdaptMediaReferencesRoundTrip(t *testing.T) {
	for _, role := range []domainmessage.Role{domainmessage.RoleUser, domainmessage.RoleAssistant} {
		for _, kind := range []domainmessage.ContentPartType{
			domainmessage.ContentPartImageURL, domainmessage.ContentPartAudioURL,
			domainmessage.ContentPartVideoURL, domainmessage.ContentPartFileURL,
		} {
			for _, source := range []string{"url", "base64", "file_id"} {
				t.Run(string(role)+"/"+string(kind)+"/"+source, func(t *testing.T) {
					part := domainmessage.ContentPart{Type: kind, MIMEType: "application/octet-stream", Extra: map[string]any{"provider": "part-metadata"}}
					switch source {
					case "url":
						part.URL = "https://example.com/media"
					case "base64":
						part.Base64Data = "bWVkaWE="
					case "file_id":
						part.FileID = "files/provider-media"
					}
					input := []domainmessage.Message{{Role: role, ContentParts: []domainmessage.ContentPart{part}, Extra: map[string]any{"provider": "message-metadata"}}}
					got := AdaptMessagesFromRunner(AdaptMessages(input))
					if len(got) != 1 || got[0].Role != role || !reflect.DeepEqual(got[0].ContentParts, input[0].ContentParts) || !reflect.DeepEqual(got[0].Extra, input[0].Extra) {
						t.Fatalf("media round trip = %#v, want %#v", got, input)
					}
				})
			}
		}
	}
}

func TestHistoryAuthorLabelsAreStableAcrossRetriesAndSwitches(t *testing.T) {
	original := []*schema.Message{
		{Role: schema.Assistant, Name: "coordinator", Content: "first"},
		schema.UserMessage("again"),
		{Role: schema.Assistant, Name: "coordinator", Content: "second"},
		{Role: schema.Assistant, Name: "remote", ToolCalls: []schema.ToolCall{{ID: "lookup"}}},
		schema.ToolMessage("result", "lookup"),
		{Role: schema.Assistant, Name: "remote", AssistantGenMultiContent: []schema.MessageOutputPart{{Type: schema.ChatMessagePartTypeText, Text: "third", Extra: map[string]any{"signature": "original"}}}},
		{Role: schema.Assistant, Name: "remote", Content: "fourth"},
		{Role: schema.Assistant, Name: "coordinator", Content: "fifth"},
	}
	got := AuthorTextLabel.messages(original)
	if got[0].Content != "【coordinator】\nfirst" || got[2].Content != "second" || got[3].Content != "" || got[4] != original[4] || !reflect.DeepEqual(got[3].ToolCalls, original[3].ToolCalls) ||
		got[6].Content != "fourth" || got[7].Content != "【coordinator】\nfifth" {
		t.Fatalf("unexpected author transitions: %+v", got)
	}
	parts := got[5].AssistantGenMultiContent
	if len(parts) != 2 || parts[0].Text != "【remote】\n" || !reflect.DeepEqual(parts[1:], original[5].AssistantGenMultiContent) {
		t.Fatalf("labeled content parts = %+v", parts)
	}
	for i := range original {
		if !reflect.DeepEqual(AuthorTextLabel.messages(original[:i+1]), got[:i+1]) {
			t.Fatalf("appending after message %d changed the prefix", i)
		}
	}
	if original[0].Content != "first" || original[0].Name != "coordinator" || !reflect.DeepEqual(AuthorTextLabel.messages(got), got) {
		t.Fatal("replay accumulated labels or changed canonical history")
	}
	if !reflect.DeepEqual(AuthorNameField.messages(original), original) {
		t.Fatal("native participant names changed the original content")
	}
	custom := AuthorNameField.messages([]*schema.Message{{Role: schema.Assistant, Name: "远程助手", Content: "answer"}})
	if custom[0].Name != "" || custom[0].Content != "【远程助手】\nanswer" {
		t.Fatalf("custom author = %+v", custom[0])
	}
	afterSummary := AuthorTextLabel.messages([]*schema.Message{schema.SystemMessage("summary"), original[6]})
	if afterSummary[1].Content != "【remote】\nfourth" {
		t.Fatal("first assistant after compaction lost its author")
	}
}

func TestHistoryAuthorKeepsSignedTextIntact(t *testing.T) {
	original := &schema.Message{Role: schema.Assistant, Name: "writer", Content: "signed text", Extra: map[string]any{"gemini_thought_signature": []byte("signature")}}
	result := AuthorTextLabel.messages([]*schema.Message{original})[0]
	parts := result.AssistantGenMultiContent
	if len(parts) != 2 || parts[0].Text != "【writer】\n" || parts[1].Text != original.Content || !reflect.DeepEqual(parts[1].Extra, original.Extra) || len(original.AssistantGenMultiContent) != 0 {
		t.Fatalf("signed text changed: %+v", result)
	}
}
