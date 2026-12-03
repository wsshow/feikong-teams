package visitor

import "fkteams/internal/app/agent/catalog/common"

// DefaultDefinition 创建远程工作空间智能体。
func DefaultDefinition() common.Definition {
	return common.Definition{Name: "remote", Description: "管理已连接的远程工作空间，查询多台服务器并读写文件。", Instruction: visitorPrompt, Profile: common.ProfileBare, ToolNames: []string{"remote"}}
}
