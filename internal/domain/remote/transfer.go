package remote

import (
	"fmt"
	"path"
)

// MaxUploadParts 限制单个上传的分块数和合并时的内存开销。
const MaxUploadParts = 16

// UploadPartPath 在目标同目录构造系统生成的暂存分块名。
func UploadPartPath(name, id string, index int) string {
	return path.Join(path.Dir(name), fmt.Sprintf(".fkteams-upload-%s-%02d", id, index))
}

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

// UploadTarget 固定一次上传获准使用的服务器、账号、目录和相对路径。
type UploadTarget struct {
	Workspace   Workspace `json:"workspace"`
	Address     string    `json:"address"`
	Fingerprint string    `json:"fingerprint"`
	User        string    `json:"user"`
	Path        string    `json:"path"`
}
