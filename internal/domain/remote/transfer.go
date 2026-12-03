package remote

// FileSnapshot 标识分块读取时核对的文件、服务器身份和登录账号。
type FileSnapshot struct {
	Workspace   Workspace `json:"workspace"`
	Address     string    `json:"address"`
	Fingerprint string    `json:"fingerprint"`
	User        string    `json:"user"`
	Size        int64     `json:"size"`
	Modified    int64     `json:"modified"`
}

// FileBlock 保存一次有界读取的数据；零长度读取仅查询快照。
type FileBlock struct {
	Snapshot FileSnapshot
	Data     []byte
}
