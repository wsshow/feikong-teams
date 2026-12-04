package visitor

import "fkteams/internal/app/agent/catalog/common"

// DefaultDefinition 创建远程服务器智能体。
func DefaultDefinition() common.Definition {
	return common.Definition{Name: "remote", Description: "在已连接的远程主机或绑定终端上执行授权运维并验证结果。", Instruction: visitorPrompt, Profile: common.ProfileBare, ToolNames: []string{"remote"}}
}
