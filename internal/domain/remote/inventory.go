package remote

// ManagedHost 包含主机及已配置的公开指纹。
type ManagedHost struct {
	Host
	SavedUser string       `json:"saved_user,omitempty"`
	Profile   *ReadProfile `json:"profile,omitempty"`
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
	JobPolicy     JobPolicy         `json:"job_policy"`
	Editors       []EditorGrant     `json:"editors"`
	Routes        []Route           `json:"routes"`
	VaultProfiles []VaultProfile    `json:"vault_profiles"`
	Credentials   []AgentCredential `json:"credentials"`
	Hosts         []ManagedHost     `json:"hosts"`
	Workspaces    []WorkspaceGrants `json:"workspaces"`
	Managers      []string          `json:"managers"`
	Keys          []ReadKeyInfo     `json:"keys"`
}

// SignerStatus 是已登记身份在服务端 SSH Agent 中的公开状态。
type SignerStatus struct {
	Loaded    bool   `json:"loaded"`
	Algorithm string `json:"algorithm,omitempty"`
	Version   int64  `json:"version"`
}

// VaultProfile 标识主机专用的管理员实连凭证，仅包含可公开的配置。
type VaultProfile struct {
	HostAlgorithm string `json:"host_algorithm,omitempty"`
	HostID        string `json:"host_id"`
	Username      string `json:"username"`
	HostKey       string `json:"host_key"`
	Kind          string `json:"kind"`
	Revision      string `json:"revision"`
}

// EditorGrant 表示一位 Web 用户对指定工作空间的编辑权限。
type EditorGrant struct {
	Workspace string `json:"workspace"`
	User      string `json:"user"`
}
