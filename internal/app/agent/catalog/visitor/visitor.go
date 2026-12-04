package visitor

import "fkteams/internal/app/agent/catalog/common"

// DefaultDefinition 创建远程服务器智能体。
func DefaultDefinition() common.Definition {
	return common.Definition{Name: "remote", Description: "查询已连接的远程服务器、浏览目录和读取文件。", Instruction: visitorPrompt, Profile: common.ProfileBare, ToolNames: []string{"remote"}}
}
