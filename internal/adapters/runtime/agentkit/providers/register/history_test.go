package register

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	modelproviders "fkteams/internal/adapters/model/providers"
	kitruntime "fkteams/internal/adapters/runtime/agentkit"
	eventlog "fkteams/internal/adapters/storage/file/history"
	"fkteams/internal/adapters/storage/sqlite"
	"fkteams/internal/app/chat"
	runtimeport "fkteams/internal/ports/runtime"
)

// 旧会话的完整消息只有 role，实际供应商请求仍应包含事件上记录的作者。
func TestRestoredSQLiteHistorySendsAuthorsToProvider(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "")
	dir := t.TempDir()
	db, err := sqlite.Open(t.Context(), filepath.Join(dir, "history.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	docs, err := sqlite.NewDocuments(db, dir)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "sessions", "chat", eventlog.TranscriptFileName)
	const transcript = `{"id":"q1","type":"user_message","message":{"role":"user","content":"你能干啥"}}
{"id":"a1","type":"assistant_message","agent":"coordinator","message":{"role":"assistant","content":"可以派发任务"}}
{"id":"q2","type":"user_message","message":{"role":"user","content":"你有哪些工具"}}
{"id":"a2","type":"assistant_message","agent":"remote","message":{"role":"assistant","content":"可以读取远程文件"}}
`
	if err := docs.Append(path, []byte(transcript)); err != nil {
		t.Fatal(err)
	}
	recorder := eventlog.NewHistoryRecorder()
	recorder.Documents = docs
	if err := recorder.LoadFromFile(path); err != nil {
		t.Fatal(err)
	}
	input := chat.BuildTurnInput(recorder, "继续")
	registry := modelproviders.NewRegistry()
	RegisterDefaults(registry, nil)
	for _, provider := range []modelproviders.Type{modelproviders.OpenAI, modelproviders.Claude} {
		t.Run(string(provider), func(t *testing.T) {
			type wireRequest struct {
				Messages []struct {
					Role    string
					Name    string
					Content json.RawMessage
				}
			}
			sent := make(chan wireRequest, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request wireRequest
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
				}
				sent <- request
				w.Header().Set("Content-Type", "application/json")
				if provider == modelproviders.Claude {
					fmt.Fprint(w, `{"id":"reply","type":"message","role":"assistant","model":"mock","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":10,"output_tokens":2}}`)
				} else {
					fmt.Fprint(w, `{"id":"reply","choices":[{"index":0,"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`)
				}
			}))
			defer server.Close()
			model, err := registry.NewChatModel(t.Context(), &modelproviders.Config{Provider: provider, Model: "mock", BaseURL: server.URL, APIKey: "test-only"})
			if err != nil {
				t.Fatal(err)
			}
			agent, err := kitruntime.NewChatModelAgent(t.Context(), &runtimeport.ChatAgentConfig{Name: "remote", Model: model, MaxIterations: 2})
			if err != nil {
				t.Fatal(err)
			}
			runner, err := kitruntime.NewRunnerFromConfig(t.Context(), runtimeport.RunnerConfig{Agent: agent})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := runner.Run(t.Context(), input, runtimeport.RunOptions{}); err != nil {
				t.Fatal(err)
			}
			request := <-sent
			if len(request.Messages) > 0 && request.Messages[0].Role == "system" {
				request.Messages = request.Messages[1:]
			}
			if len(request.Messages) != 5 {
				t.Fatalf("unexpected request messages: %+v", request.Messages)
			}
			for i, author := range []string{"coordinator", "remote"} {
				pos := i*2 + 1
				msg := request.Messages[pos]
				if msg.Role != "assistant" || input.Context[pos].Name != author {
					t.Fatalf("lost author or role at %d: %+v", pos, msg)
				}
				if provider == modelproviders.Claude {
					var blocks []struct{ Text string }
					if err := json.Unmarshal(msg.Content, &blocks); err != nil || len(blocks) != 1 || blocks[0].Text != "【"+author+"】\n"+input.Context[pos].Content {
						t.Fatalf("Claude assistant %d: %s", pos, msg.Content)
					}
				} else {
					var content string
					if err := json.Unmarshal(msg.Content, &content); err != nil || content != input.Context[pos].Content || msg.Name != author {
						t.Fatalf("OpenAI assistant %d: %+v", pos, msg)
					}
				}
			}
		})
	}
	stored, err := docs.Read(path)
	if err != nil || string(stored) != transcript {
		t.Fatal("request preparation changed the transcript")
	}
}
