package coordinator

import (
	"context"
	"fkteams/internal/app/agent/catalog/common"
	runtimeport "fkteams/internal/ports/runtime"
)

func DefaultDefinition(agentTools ...runtimeport.Tool) common.Definition {
	return common.Definition{
		Name:        "coordinator",
		Description: "负责团队任务的分工、验收和最终交付，可直接处理简单工作。",
		Instruction: coordinatorPrompt,
		Profile:     common.ProfileTeam,
		ToolNames:   []string{"todo", "file", "command", "scheduler", "ask", "javascript"},
		Tools:       agentTools,
	}
}

func NewAgent(ctx context.Context, agentTools ...runtimeport.Tool) (runtimeport.Agent, error) {
	return common.BuildAgent(ctx, DefaultDefinition(agentTools...))
}
