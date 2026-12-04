package message

import (
	"strings"
	"time"
)

// QueueKind 表示转向输入或后续任务。
type QueueKind string

const (
	QueueFollowUp QueueKind = "follow_up"
	QueueSteering QueueKind = "steering"
)

// QueuedMessage 是等待消费的用户输入或后台结果。
type QueuedMessage struct {
	ProcessCompletion bool          `json:"process_completion,omitempty"`
	ID                string        `json:"queue_id"`
	Kind              QueueKind     `json:"kind"`
	Text              string        `json:"text,omitempty"`
	Parts             []ContentPart `json:"parts,omitempty"`
	DisplayText       string        `json:"display_text,omitempty"`
	CreatedAt         time.Time     `json:"created_at"`
	UpdatedAt         time.Time     `json:"updated_at,omitempty"`
	TerminalID        string        `json:"terminal_id,omitempty"` // 由终端入口验证并绑定，通用会话不能授予。
}

// IsProcessCompletion 识别后台结果，兼容旧版本按任务 ID 生成的通知。
func (m QueuedMessage) IsProcessCompletion() bool {
	return m.ProcessCompletion || (strings.HasPrefix(m.ID, "proc_") && m.DisplayText == "后台命令完成："+m.ID)
}

// UserQueueItems 提取供用户查看和操作的队列项，保留排队顺序。
func UserQueueItems(items []QueuedMessage) []QueuedMessage {
	visible := make([]QueuedMessage, 0, len(items))
	for _, item := range items {
		if !item.IsProcessCompletion() {
			visible = append(visible, item)
		}
	}
	return visible
}

func (m QueuedMessage) Message() Message {
	msg := Message{
		Role:    RoleUser,
		Content: m.Text,
	}
	if len(m.Parts) > 0 {
		msg.Content = ""
		msg.ContentParts = append([]ContentPart(nil), m.Parts...)
	}
	return msg
}
