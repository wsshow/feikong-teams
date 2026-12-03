package remote

// RouteNodeFacts 是一次只读目录快照中的节点及其公开信任材料。
type RouteNodeFacts struct {
	ID       string
	Address  string
	HostKey  string
	Identity string
	Revoked  bool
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
