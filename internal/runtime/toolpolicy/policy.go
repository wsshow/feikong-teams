package toolpolicy

import (
	"context"
	"fmt"

	runtimeport "fkteams/internal/ports/runtime"
	"fkteams/internal/runtime/approval"
)

// ToolPolicy 复用工具契约中的策略元数据。
type ToolPolicy = runtimeport.ToolPolicyMetadata

var toolPolicies = map[string]ToolPolicy{
	// 文件
	"file_read":   readOnlyPolicy(approval.StoreFile, true),
	"grep":        readOnlyPolicy(approval.StoreFile, true),
	"file_list":   readOnlyPolicy(approval.StoreFile, true),
	"glob":        readOnlyPolicy(approval.StoreFile, true),
	"file_write":  destructivePolicy(approval.StoreFile, true),
	"file_append": destructivePolicy(approval.StoreFile, true),
	"file_edit":   destructivePolicy(approval.StoreFile, true),
	"file_patch":  destructivePolicy(approval.StoreFile, true),

	// Git 工具
	"git_status":   readOnlyPolicy("", false),
	"git_log":      readOnlyPolicy("", false),
	"git_diff":     readOnlyPolicy("", false),
	"git_init":     destructivePolicy(approval.StoreGit, false),
	"git_add":      destructivePolicy(approval.StoreGit, false),
	"git_commit":   destructivePolicy(approval.StoreGit, false),
	"git_checkout": destructivePolicy(approval.StoreGit, false),
	"git_reset":    destructivePolicy(approval.StoreGit, false),
	"git_remove":   destructivePolicy(approval.StoreGit, false),
	"git_branch":   destructivePolicy(approval.StoreGit, false),
	"git_tag":      destructivePolicy(approval.StoreGit, false),
	"git_remote":   destructivePolicy(approval.StoreGit, false),
	"git_config":   destructivePolicy(approval.StoreGit, false),
	"git_clean":    destructivePolicy(approval.StoreGit, false),

	// 命令和分发
	"execute":        destructivePolicy(approval.StoreCommand, false),
	"process_read":   readOnlyPolicy("", false),
	"process_list":   readOnlyPolicy("", false),
	"process_stop":   destructivePolicy(approval.StoreCommand, false),
	"dispatch_tasks": destructivePolicy(approval.StoreDispatch, false),

	// 远程工作空间与 SSH 工具
	"remote_workspaces":      readOnlyPolicy("", false),
	"remote_build_profiles":  readOnlyPolicy("", false),
	"remote_build_list":      readOnlyPolicy("", false),
	"remote_build_get":       readOnlyPolicy("", false),
	"remote_build_output":    readOnlyPolicy("", false),
	"remote_build_start":     destructivePolicy(approval.StoreCommand, false),
	"remote_build_cancel":    destructivePolicy(approval.StoreCommand, false),
	"remote_task_submit":     destructivePolicy("", false),
	"remote_task_list":       readOnlyPolicy("", false),
	"remote_task_get":        readOnlyPolicy("", false),
	"remote_task_output":     readOnlyPolicy("", false),
	"remote_task_cancel":     destructivePolicy("", false),
	"remote_output_read":     readOnlyPolicy("", false),
	"remote_exec":            readOnlyPolicy("", false),
	"remote_process_signal":  destructivePolicy(approval.StoreCommand, false),
	"remote_service_control": destructivePolicy(approval.StoreCommand, false),
	"remote_hosts":           readOnlyPolicy("", false),
	"remote_capabilities":    readOnlyPolicy("", false),
	"remote_info_many":       readOnlyPolicy("", false),
	"remote_read_many":       readOnlyPolicy("", false),
	"remote_stat":            readOnlyPolicy("", false),
	"remote_find":            readOnlyPolicy("", false),
	"remote_info":            readOnlyPolicy("", false),
	"remote_sync_tree":       destructivePolicy(approval.StoreFile, false),
	"remote_sync":            destructivePolicy(approval.StoreFile, false),
	"remote_upload":          destructivePolicy(approval.StoreFile, false),
	"remote_upload_start":    destructivePolicy(approval.StoreFile, false),
	"remote_download_start":  destructivePolicy(approval.StoreFile, false),
	"remote_transfer_status": readOnlyPolicy("", false),
	"remote_transfer_resume": destructivePolicy(approval.StoreFile, false),
	"remote_transfer_pause":  destructivePolicy("", false),
	"remote_transfer_cancel": destructivePolicy("", false),
	"remote_download":        destructivePolicy(approval.StoreFile, false),
	"remote_edit":            destructivePolicy(approval.StoreFile, false),
	"remote_create_text":     destructivePolicy(approval.StoreFile, false),
	"remote_list_dir":        readOnlyPolicy("", false),
	"remote_read":            readOnlyPolicy("", false),

	// Bun 脚本
	"bun_init_env":        destructivePolicy("", false),
	"bun_install_package": destructivePolicy("", false),
	"bun_remove_package":  destructivePolicy("", false),
	"bun_clean_env":       destructivePolicy("", false),
	"bun_run_script":      destructivePolicy("", false),
	"bun_list_package":    readOnlyPolicy("", false),
	"bun_get_env_info":    readOnlyPolicy("", false),

	// uv 脚本
	"uv_init_env":        destructivePolicy("", false),
	"uv_install_package": destructivePolicy("", false),
	"uv_remove_package":  destructivePolicy("", false),
	"uv_clean_env":       destructivePolicy("", false),
	"uv_run_script":      destructivePolicy("", false),
	"uv_run_code":        destructivePolicy("", false),
	"uv_format_code":     destructivePolicy("", false),
	"uv_list_package":    readOnlyPolicy("", false),
	"uv_get_env_info":    readOnlyPolicy("", false),
	"uv_check_syntax":    readOnlyPolicy("", false),

	// 调度器
	"schedule_update": destructivePolicy("", false),
	"schedule_result": readOnlyPolicy("", false),
	"schedule_list":   readOnlyPolicy("", false),
	"schedule_add":    destructivePolicy("", false),
	"schedule_cancel": destructivePolicy("", false),
	"schedule_delete": destructivePolicy("", false),

	// 持久任务
	"task_list": readOnlyPolicy("", false),
	"task_save": destructivePolicy("", false),

	// 长期记忆
	"memory_recall": readOnlyPolicy("", false),
	"memory_save":   destructivePolicy("", false),
	"memory_forget": destructivePolicy("", false),

	// TODO 工具
	"todo_list":         readOnlyPolicy("", false),
	"todo_add":          destructivePolicy("", false),
	"todo_update":       destructivePolicy("", false),
	"todo_delete":       destructivePolicy("", false),
	"todo_batch_add":    destructivePolicy("", false),
	"todo_batch_delete": destructivePolicy("", false),
	"todo_clear":        destructivePolicy("", false),

	// 搜索、抓取、文档和提问
	"search":                  readOnlyPolicy("", false),
	"fetch":                   readOnlyPolicy("", false),
	"get_document_info":       readOnlyPolicy("", false),
	"read_document_smart":     readOnlyPolicy("", false),
	"read_document_by_pages":  readOnlyPolicy("", false),
	"read_document_by_lines":  readOnlyPolicy("", false),
	"ask_questions":           readOnlyPolicy("", false),
	"session_attachment_list": readOnlyPolicy("", false),
	"session_attachment_read": readOnlyPolicy("", false),
	"session_search":          readOnlyPolicy("", false),
	"session_read":            readOnlyPolicy("", false),
	"assistant_capabilities":  readOnlyPolicy("", false),
	"assistant_profile":       readOnlyPolicy("", false),
	"assistant_rename":        destructivePolicy("", false),

	// Excel 读取
	"excel_open_workbook":       readOnlyPolicy("", false),
	"excel_get_cell_value":      readOnlyPolicy("", false),
	"excel_get_rows":            readOnlyPolicy("", false),
	"excel_get_row":             readOnlyPolicy("", false),
	"excel_get_col":             readOnlyPolicy("", false),
	"excel_get_sheet_data":      readOnlyPolicy("", false),
	"excel_get_all_sheets_data": readOnlyPolicy("", false),

	// Excel 写入
	"excel_create_workbook":        destructivePolicy("", false),
	"excel_save_workbook":          destructivePolicy("", false),
	"excel_set_workbook_props":     destructivePolicy("", false),
	"excel_create_sheet":           destructivePolicy("", false),
	"excel_delete_sheet":           destructivePolicy("", false),
	"excel_rename_sheet":           destructivePolicy("", false),
	"excel_copy_sheet":             destructivePolicy("", false),
	"excel_set_active_sheet":       destructivePolicy("", false),
	"excel_set_sheet_visible":      destructivePolicy("", false),
	"excel_set_cell_value":         destructivePolicy("", false),
	"excel_set_cell_formula":       destructivePolicy("", false),
	"excel_merge_cells":            destructivePolicy("", false),
	"excel_unmerge_cells":          destructivePolicy("", false),
	"excel_set_cell_style":         destructivePolicy("", false),
	"excel_set_row_height":         destructivePolicy("", false),
	"excel_set_col_width":          destructivePolicy("", false),
	"excel_insert_row":             destructivePolicy("", false),
	"excel_remove_row":             destructivePolicy("", false),
	"excel_insert_col":             destructivePolicy("", false),
	"excel_remove_col":             destructivePolicy("", false),
	"excel_create_style":           destructivePolicy("", false),
	"excel_set_conditional_format": destructivePolicy("", false),
	"excel_add_picture":            destructivePolicy("", false),
	"excel_add_chart":              destructivePolicy("", false),
	"excel_batch_create_sheets":    destructivePolicy("", false),
	"excel_batch_delete_sheets":    destructivePolicy("", false),
	"excel_batch_set_cell_values":  destructivePolicy("", false),
	"excel_batch_fill_rows":        destructivePolicy("", false),
	"excel_batch_fill_cols":        destructivePolicy("", false),
	"excel_batch_insert_rows":      destructivePolicy("", false),
	"excel_batch_remove_rows":      destructivePolicy("", false),
	"excel_batch_insert_cols":      destructivePolicy("", false),
	"excel_batch_remove_cols":      destructivePolicy("", false),
	"excel_batch_set_cell_styles":  destructivePolicy("", false),
}

func readOnlyPolicy(approvalStore string, externalPath bool) ToolPolicy {
	return ToolPolicy{
		ReadOnly:      true,
		ApprovalStore: approvalStore,
		ExternalPath:  externalPath,
	}
}

func destructivePolicy(approvalStore string, externalPath bool) ToolPolicy {
	return ToolPolicy{
		Destructive:   true,
		Serialize:     true,
		ApprovalStore: approvalStore,
		ExternalPath:  externalPath,
	}
}

func PolicyForTool(toolName string) (ToolPolicy, bool) {
	policy, ok := toolPolicies[toolName]
	return policy, ok
}

func ShouldSerializeTool(toolName string) bool {
	policy, ok := PolicyForTool(toolName)
	return ok && policy.Serialize
}

func IsPolicyRequired(info *runtimeport.ToolInfo) bool {
	if info == nil {
		return false
	}
	return info.Policy.Required
}

// MarkPolicyRequired 标记工具必须在策略表中声明安全策略。
func MarkPolicyRequired(tools []runtimeport.Tool) error {
	infos, err := runtimeport.ToolInfos(context.Background(), tools)
	if err != nil {
		return err
	}
	for _, info := range infos {
		info.Policy.Required = true
	}
	return nil
}

// ClassifyTool 为工具设置策略元数据。
func ClassifyTool(tool runtimeport.Tool) error { return ClassifyTools([]runtimeport.Tool{tool}) }

// ClassifyTools 在校验完整列表后统一应用策略，失败时不留下部分修改。
func ClassifyTools(tools []runtimeport.Tool) error {
	infos, err := runtimeport.ToolInfos(context.Background(), tools)
	if err != nil {
		return err
	}
	policies := make([]runtimeport.ToolPolicyMetadata, len(infos))
	for i, info := range infos {
		policy, ok := PolicyForTool(info.Name)
		if !ok {
			if info.Policy.Required {
				return fmt.Errorf("missing tool policy: %s", info.Name)
			}
			policies[i] = info.Policy
			continue
		}
		policy.Required = info.Policy.Required
		policies[i] = policy
	}
	for i, info := range infos {
		info.Policy = policies[i]
	}
	return nil
}
