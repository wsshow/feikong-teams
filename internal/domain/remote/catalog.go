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

// Principal 标识由传输入口认证的调用者或受委派智能体。
type Principal struct {
	Kind string `json:"kind"`
	ID   string `json:"id"`
}
