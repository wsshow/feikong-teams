// Package remote 定义远程资源的身份、目录和访问主体。
package remote

// Host 是登记的目标主机。Address 使用带端口的规范地址。
type Host struct {
	ID      string `json:"id"`
	Address string `json:"address"`
}

// Workspace 将稳定 ID 绑定到主机中的目录。
type Workspace struct {
	ID     string `json:"id"`
	HostID string `json:"host_id"`
	Root   string `json:"root"`
}

// FileCapabilities 报告服务器声明的文件扩展和用户当前的应用内编辑权。
type FileCapabilities struct {
	SSHExec            string   `json:"ssh_exec"`
	BuildProfiles      []string `json:"build_profiles,omitempty"`
	BuildProbe         string   `json:"build_probe,omitempty"`
	TerminalMode       string   `json:"terminal_mode"`
	GeneralShell       bool     `json:"general_shell"`
	InteractivePTY     bool     `json:"interactive_pty"`
	PortForwarding     bool     `json:"port_forwarding"`
	ServiceActions     []string `json:"service_actions,omitempty"`
	ServiceQueries     []string `json:"service_queries,omitempty"`
	DiagnosticCommands []string `json:"diagnostic_commands,omitempty"`
	AtomicCreate       bool     `json:"atomic_create"`
	AtomicReplace      bool     `json:"atomic_replace"`
	DiskStats          bool     `json:"disk_stats"`
	TextEditGranted    bool     `json:"text_edit_granted"`
}

// HostInfo 描述当前连接的账号、工作空间磁盘和可用的运行时间信息。
type HostInfo struct {
	OutputContinuation
	Metrics           *SystemMetrics `json:"metrics,omitempty"`
	System            string         `json:"system,omitempty"`
	Processes         []string       `json:"processes,omitempty"`
	Services          []string       `json:"services,omitempty"`
	DetailUnavailable bool           `json:"detail_unavailable,omitempty"`
	DetailTruncated   bool           `json:"detail_truncated,omitempty"`
	Workspace         Workspace      `json:"workspace"`
	User              string         `json:"user"`
	Uptime            string         `json:"uptime,omitempty"`
	Disk              *DiskSpace     `json:"disk,omitempty"`
}

// SystemMetrics 保存一次采集中的可用指标；未提供的数据不填零。
type SystemMetrics struct {
	Load   *[3]float64  `json:"load_average,omitempty"`
	Memory *MemoryUsage `json:"memory,omitempty"`
}

// MemoryUsage 使用字节记录系统内存容量和可供应用使用的容量。
type MemoryUsage struct {
	Total     uint64 `json:"total_bytes"`
	Available uint64 `json:"available_bytes"`
}

// DiskSpace 是工作空间所在文件系统的容量与普通用户可用字节数。
type DiskSpace struct {
	TotalBytes     uint64 `json:"total_bytes"`
	AvailableBytes uint64 `json:"available_bytes"`
}

// Principal 标识由传输入口认证的调用者或受委派智能体。
type Principal struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}

// ReadProfile 绑定经过管理员核对的主机指纹和本机 SSH Agent 签名身份。
type ReadProfile struct {
	CredentialID string `json:"credential_id,omitempty"`
	Username     string `json:"username"`
	HostKey      string `json:"host_key"`
	Identity     string `json:"identity"`
}

// ReadTarget 是一次经授权的文件读取所需的固定目标。
type ReadTarget struct {
	RouteID   string
	Prefix    []RouteNodeFacts
	Workspace Workspace
	Address   string
	Profile   ReadProfile
}

// AuditEntry 描述远程资源操作的最小审计事实。
type AuditEntry struct {
	Sequence int64       `json:"sequence"`
	At       string      `json:"at"`
	Action   string      `json:"action"`
	Resource string      `json:"resource"`
	Actors   []Principal `json:"actors"`
	Subject  *Principal  `json:"subject,omitempty"`
	Outcome  string      `json:"outcome"`
}

// LocalAdmin 表示已持有应用目录锁的本机管理入口。
func LocalAdmin() Principal { return Principal{Kind: "system", ID: "local-admin"} }

// WorkspaceGrants 供权限管理员查看一个工作空间及其读取授权。
type WorkspaceGrants struct {
	Workspace Workspace   `json:"workspace"`
	Readers   []Principal `json:"readers"`
}

// DirectoryEntry 是工作空间当前目录下可访问的普通文件或目录。
type DirectoryEntry struct {
	Name      string `json:"name"`
	Directory bool   `json:"directory"`
	Size      int64  `json:"size"`
	Modified  int64  `json:"modified"`
}

// DirectoryPage 按名称返回一页条目，Next 用于继续读取。
type DirectoryPage struct {
	Entries []DirectoryEntry `json:"entries"`
	Next    string           `json:"next,omitempty"`
}
