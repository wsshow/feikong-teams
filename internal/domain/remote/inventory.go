package remote

// ManagedHost 包含主机及已配置的公开指纹。
type ManagedHost struct {
	Host
	Profile *ReadProfile `json:"profile,omitempty"`
}

// ReadKeyInfo 只公开可用于管理凭据的元数据。
type ReadKeyInfo struct {
	ID      string    `json:"id"`
	Subject Principal `json:"subject"`
	Expires int64     `json:"expires"`
}

// OwnerInventory 是同一时刻的远程资源目录快照。
type OwnerInventory struct {
	Hosts      []ManagedHost     `json:"hosts"`
	Workspaces []WorkspaceGrants `json:"workspaces"`
	Managers   []string          `json:"managers"`
	Keys       []ReadKeyInfo     `json:"keys"`
}
