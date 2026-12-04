package remote

// OutputCursor 指向同一工作空间、同一次 SSH 采集的下一个字节。
type OutputCursor struct {
	WorkspaceID string `json:"workspace_id,omitempty"`
	HostID      string `json:"host_id,omitempty"`
	OutputID    string `json:"output_id" jsonschema:"required"`
	Offset      int    `json:"offset" jsonschema:"required"`
}

// OutputContinuation 区分可以续读的快照和采集上限外丢弃的内容。
type OutputContinuation struct {
	NextPage         *OutputCursor `json:"next_page,omitempty"`
	NextAction       string        `json:"next_action,omitempty"`
	NextTool         string        `json:"next_tool,omitempty"`
	CaptureTruncated bool          `json:"capture_truncated,omitempty"`
}

// OutputPage 返回一次采集的连续原文。
type OutputPage struct {
	Output string `json:"output"`
	OutputContinuation
}
