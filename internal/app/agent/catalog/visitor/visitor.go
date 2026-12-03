package visitor

import "fkteams/internal/app/agent/catalog/common"

// DefaultDefinition 创建只读远程工作空间智能体。
func DefaultDefinition() common.Definition {
	return common.Definition{Name: "remote", Description: "读取已授权的远程工作空间资料。", Instruction: visitorPrompt, Profile: common.ProfileBare, ToolNames: []string{"remote"}}
}
