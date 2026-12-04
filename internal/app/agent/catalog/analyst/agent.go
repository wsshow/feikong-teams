package analyst

import (
	"context"
	"fkteams/internal/app/agent/catalog/common"

	runtimeport "fkteams/internal/ports/runtime"
)

func DefaultDefinition() common.Definition {
	return common.Definition{
		Name:        "analyst",
		Description: "分析结构化数据，核对指标口径、计算结果和工作簿。",
		Instruction: analystPrompt,
		Profile:     common.ProfileFull,
		ToolNames:   []string{"todo", "excel", "file", "uv", "doc"},
	}
}

func NewAgent(ctx context.Context) (runtimeport.Agent, error) {
	return common.BuildAgent(ctx, DefaultDefinition())
}
