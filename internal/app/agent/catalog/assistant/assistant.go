package assistant

import (
	"context"
	"fkteams/internal/app/agent/catalog/common"

	runtimeport "fkteams/internal/ports/runtime"
)

func DefaultDefinition() common.Definition {
	return common.Definition{
		Name:           "generalist",
		Description:    "整理多份文档、附件和网页，交付附出处的摘要、差异或交接清单。",
		Instruction:    assistantPrompt,
		Profile:        common.ProfileFull,
		ToolNames:      []string{"command", "file", "search", "fetch", "ask", "doc"},
		DispatchConfig: &runtimeport.DispatchConfig{},
	}
}

func NewAgent(ctx context.Context) (runtimeport.Agent, error) {
	return common.BuildAgent(ctx, DefaultDefinition())
}
