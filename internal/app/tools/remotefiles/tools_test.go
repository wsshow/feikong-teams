package remotefiles

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"

	port "fkteams/internal/ports/remote"
	rt "fkteams/internal/ports/runtime"
)

func TestReadFileContinuesAtCharacterBoundaryAndRejectsVersionChanges(t *testing.T) {
	data := []byte(strings.Repeat("文", 7000))
	if got := describeFile(nil, port.ErrFileTooLarge, fileInput{}); !strings.Contains(got.ErrorMessage, "start_download") {
		t.Fatal("missing large-file fallback")
	}
	first := describeFile(data, nil, fileInput{WorkspaceID: "w", Path: "f"})
	if first.NextPage == nil || first.NextTool != "remote_file" || first.NextAction != "read" || first.Version != "" || !utf8.ValidString(first.Text) || first.NextPage.Path != "f" || first.NextPage.WorkspaceID != "w" {
		t.Fatal("invalid first page")
	}
	last := describeFile(data, nil, *first.NextPage)
	if last.NextPage != nil || last.Version == "" || first.Text+last.Text != string(data) {
		t.Fatal("invalid final page")
	}
	changed := append(data, 'a')
	if got := describeFile(changed, nil, *first.NextPage); got.ErrorMessage == "" || got.Text != "" {
		t.Fatal("mixed file versions")
	}
	bad := *first.NextPage
	bad.Offset++
	if got := describeFile(data, nil, bad); got.ErrorMessage == "" {
		t.Fatal("accepted offset inside character")
	}
}

func TestGroupValidatesOneOperationBeforeDispatch(t *testing.T) {
	calls := 0
	type input struct {
		Host string `json:"host_id"`
	}
	handler, err := rt.InferTool("remote_info", "", func(ctx context.Context, req *input) (string, error) {
		calls++
		return req.Host, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	g := groupedTool{operations: map[string]rt.Tool{"info": handler}}
	for _, args := range []string{`{}`, `{"info":null}`, `{"info":7}`, `{"info":{},"control":{}}`, `{"control":{}}`, `{"info":{"host_id":5}}`, `{"info":{"host_id":"demo","action":"stop"}}`} {
		res, err := g.Invoke(t.Context(), rt.ToolInvocation{Arguments: args})
		if err != nil || res == nil || !strings.Contains(res.Content, "error_message") || calls != 0 {
			t.Fatalf("%s: %+v, %v (calls %d)", args, res, err, calls)
		}
	}
	res, err := g.Invoke(t.Context(), rt.ToolInvocation{Arguments: `{"info":{"host_id":"demo"}}`})
	if err != nil || res.Content != "demo" || calls != 1 {
		t.Fatalf("%+v, %v (calls %d)", res, err, calls)
	}
}

func TestPublicSchemaExposesTypedRemoteOperations(t *testing.T) {
	tools, err := GetTools("remote", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, tool := range tools {
		group := tool.(*groupedTool)
		input := group.InputType().Elem()
		for i := 0; i < input.NumField(); i++ {
			field := input.Field(i)
			name, _, _ := strings.Cut(field.Tag.Get("json"), ",")
			h, ok := group.operations[name]
			if !ok || field.Type != h.(rt.ToolInputTypeProvider).InputType() || !strings.HasPrefix(field.Tag.Get("jsonschema"), "description=") {
				t.Fatalf("invalid schema for %s/%s", group.info.Name, name)
			}
			count++
		}
	}
	if count != 37 {
		t.Fatalf("expected original 37 operations, found %d", count)
	}
}
