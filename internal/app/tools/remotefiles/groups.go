package remotefiles

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"

	"fkteams/internal/app/remote"
	rt "fkteams/internal/ports/runtime"
)

type operation struct{ key, handler string }
type group struct {
	name, description string
	operations        []operation
}

func remoteGroups() []group {
	return []group{
		{"remote_host", "发现服务器、查询状态、运行只读诊断或续读命令输出。", []operation{
			{"list", "hosts"}, {"workspaces", "workspaces"}, {"info", "info"}, {"info_many", "info_many"}, {"capabilities", "capabilities"}, {"diagnose", "exec"}, {"output", "output_read"},
		}},
		{"remote_file", "在远程服务器浏览、搜索、读取和编辑文件。", []operation{
			{"list", "list_dir"}, {"stat", "stat"}, {"find", "find"}, {"read", "read"}, {"read_many", "read_many"}, {"create", "create_text"}, {"edit", "edit"},
		}},
		{"remote_service", "按服务器规则管理单个 systemd 服务。", []operation{
			{"control", "service_control"}, {"signal", "process_signal"},
		}},
		{"remote_transfer", "上传、下载、续传或在两个工作空间间同步。", []operation{
			{"upload", "upload"}, {"download", "download"}, {"start_upload", "upload_start"}, {"start_download", "download_start"},
			{"status", "transfer_status"}, {"pause", "transfer_pause"}, {"resume", "transfer_resume"}, {"cancel", "transfer_cancel"}, {"sync_file", "sync"}, {"sync_tree", "sync_tree"},
		}},
		{"remote_build", "提交服务器上已有的构建模板，查看构建状态及日志。", []operation{
			{"profiles", "build_profiles"}, {"start", "build_start"}, {"list", "build_list"}, {"get", "build_get"}, {"output", "build_output"}, {"cancel", "build_cancel"},
		}},
		{"remote_check", "提交后台文件版本核验，查看进度、结果或取消。", []operation{
			{"submit", "task_submit"}, {"list", "task_list"}, {"get", "task_get"}, {"output", "task_output"}, {"cancel", "task_cancel"},
		}},
	}
}

// ToolNames 返回助手和工具目录共用的远程工具名称。
func ToolNames() []string {
	var names []string
	for _, g := range remoteGroups() {
		names = append(names, g.name)
	}
	return names
}

type groupedTool struct {
	info       rt.ToolInfo
	input      reflect.Type
	operations map[string]rt.Tool
}

func (g *groupedTool) Info(context.Context) (*rt.ToolInfo, error) { return &g.info, nil }
func (g *groupedTool) InputType() reflect.Type                    { return g.input }

func (g *groupedTool) Invoke(ctx context.Context, call rt.ToolInvocation) (*rt.ToolResult, error) {
	if remote.TerminalTask(ctx) && g.info.Name != "remote_host" && g.info.Name != "remote_file" && g.info.Name != "remote_service" {
		return &rt.ToolResult{Content: `{"error_message":"终端协作只允许操作绑定主机，可用主机诊断、文件读取和服务管理。"}`}, nil
	}
	var args map[string]json.RawMessage
	if err := json.Unmarshal([]byte(call.Arguments), &args); err != nil || len(args) != 1 {
		return &rt.ToolResult{Content: `{"error_message":"每次请选择一项操作，并以对象传入其参数"}`}, nil
	}
	for key, raw := range args {
		if remote.TerminalTask(ctx) && g.info.Name == "remote_host" && (key == "info" || key == "info_many") {
			return &rt.ToolResult{Content: `{"error_message":"当前与管理员共用交互终端，请使用 diagnose 在同一 Shell 中查询状态。"}`}, nil
		}
		handler, ok := g.operations[key]
		if !ok || len(raw) == 0 || raw[0] != '{' {
			return &rt.ToolResult{Content: `{"error_message":"操作名称或参数无效，请按工具列出的操作填写"}`}, nil
		}
		// 每项操作只接受自己声明的参数，避免拼错字段后执行默认行为。
		input := reflect.New(handler.(rt.ToolInputTypeProvider).InputType().Elem()).Interface()
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(input); err != nil {
			return &rt.ToolResult{Content: `{"error_message":"参数字段或类型与所选操作不符"}`}, nil
		}
		call.Arguments = string(raw)
		return handler.Invoke(ctx, call)
	}
	return nil, fmt.Errorf("missing remote operation")
}

// 操作的模型参数与处理器共用 Go 类型，新增字段或修改必填项时只需改一处。
func groupTools(definitions []rt.ToolDefinition) ([]rt.Tool, error) {
	handlers, err := rt.NewTools(definitions)
	if err != nil {
		return nil, err
	}
	byName := map[string]rt.Tool{}
	for i, d := range definitions {
		byName[d.Name] = handlers[i]
	}
	var tools []rt.Tool
	for _, spec := range remoteGroups() {
		g := &groupedTool{info: rt.ToolInfo{Name: spec.name, Desc: spec.description + " 每次只传一个操作字段，其值是该操作的参数对象。"}, operations: map[string]rt.Tool{}}
		var fields []reflect.StructField
		for i, op := range spec.operations {
			name := "remote_" + op.handler
			h, ok := byName[name]
			if !ok {
				return nil, fmt.Errorf("missing remote handler %s", name)
			}
			delete(byName, name)
			g.operations[op.key] = h
			info, err := h.Info(context.Background())
			if err != nil {
				return nil, err
			}
			// 运行时从字段标签生成各操作的结构化帮助。
			tag := "json:" + strconv.Quote(op.key+",omitempty") + " jsonschema:" + strconv.Quote("description="+strings.ReplaceAll(info.Desc, ",", "，"))
			fields = append(fields, reflect.StructField{Name: fmt.Sprintf("Operation%d", i), Type: h.(rt.ToolInputTypeProvider).InputType(), Tag: reflect.StructTag(tag)})
		}
		g.input = reflect.PointerTo(reflect.StructOf(fields))
		tools = append(tools, g)
	}
	if len(byName) != 0 {
		return nil, fmt.Errorf("unmapped remote handlers: %d", len(byName))
	}
	return tools, nil
}
