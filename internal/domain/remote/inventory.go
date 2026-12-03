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

// AgentCredential 是受管 SSH Agent 身份的公开元数据。
type AgentCredential struct {
	ID          string `json:"id"`
	Fingerprint string `json:"fingerprint"`
	Version     int64  `json:"version"`
	Revoked     bool   `json:"revoked"`
}

// OwnerInventory 是同一时刻的远程资源目录快照。
type OwnerInventory struct {
	Credentials []AgentCredential `json:"credentials"`
	Hosts       []ManagedHost     `json:"hosts"`
	Workspaces  []WorkspaceGrants `json:"workspaces"`
	Managers    []string          `json:"managers"`
	Keys        []ReadKeyInfo     `json:"keys"`
}

// SignerStatus 是已登记身份在服务端 SSH Agent 中的公开状态。
type SignerStatus struct {
	Loaded    bool   `json:"loaded"`
	Algorithm string `json:"algorithm,omitempty"`
	Version   int64  `json:"version"`
}
