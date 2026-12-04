package remote

// RouteNodeFacts 是一次只读目录快照中的节点及其公开信任材料。
type RouteNodeFacts struct {
	BrowserHostKey    string
	ReadHostKey       string
	FileRoute         string
	ID                string
	Address           string
	Username          string
	CredentialID      string
	CredentialVersion int64
	HostKey           string
	Identity          string
	HostAlgorithm     string
	VaultRevision     string
	VaultKind         string
	Revoked           bool
}

// RouteReviewStep 描述一个节点的配置检查结果。
type RouteReviewStep struct {
	ID     string   `json:"id"`
	Issues []string `json:"issues"`
}

// RouteReview 反映目录中的配置状态，不代表网络连通性。
type RouteReview struct {
	Valid     bool              `json:"valid"`
	OverLimit bool              `json:"over_limit"`
	Steps     []RouteReviewStep `json:"steps"`
}

// ProbeStep 记录手动实连中一个节点的验证结果。
type ProbeStep struct {
	VerifiedHostKey string `json:"-"`
	Reused          bool   `json:"reused,omitempty"`
	ID              string `json:"id"`
	Status          string `json:"status"`
	OfferedHostKey  string `json:"offered_host_key,omitempty"` // 首次密码登录时供用户独立核对的主机指纹
}

// ProbeResult 记录本次操作共享的跳板和分别验证的目标。
type ProbeResult struct {
	Prefix  []ProbeStep `json:"prefix"`
	Targets []ProbeStep `json:"targets"`
}

// Route 保存按顺序排列的中间跳板、目标绑定和可用于并发更新的修订号。
type Route struct {
	ID       string   `json:"id"`
	Revision string   `json:"revision"`
	MaxJumps int      `json:"max_jumps"`
	Prefix   []string `json:"prefix"`
	Targets  []string `json:"targets"`
}
