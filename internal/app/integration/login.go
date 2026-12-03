// Package integration 管理外部集成的交互式登录状态。
package integration

import (
	"context"
	"errors"
	"sync"
	"time"

	"fkteams/internal/app/config"
)

// LoginStatus 是可向已登录用户展示的授权进度。
type LoginStatus struct {
	State    string `json:"state"`
	UserCode string `json:"user_code,omitempty"`
	QRImage  string `json:"qr_image,omitempty"`
}

// LoginNotice 保存通道实例最近发布的登录状态。
type LoginNotice struct {
	mu     sync.RWMutex
	status LoginStatus
}

// Publish 原子替换状态，完成或过期时清除旧二维码。
func (n *LoginNotice) Publish(status LoginStatus) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.status = status
}

// Status 返回本次启动的通道登录进度。
func (n *LoginNotice) Status() LoginStatus {
	n.mu.RLock()
	defer n.mu.RUnlock()
	if n.status.State == "" {
		return LoginStatus{State: "inactive"}
	}
	return n.status
}

// DeviceChallenge 将设备码和供应商凭据保留在服务端。轮询完成后才提供持久化回调。
type DeviceChallenge struct {
	UserCode string
	Expires  time.Time
	Interval time.Duration
	Poll     func(context.Context) (save func() error, slow bool, err error)
}

// DeviceLogin 在一个实例中限制设备授权的轮询频率，并在空闲边界更新凭据。
type DeviceLogin struct {
	mu        sync.Mutex
	start     func(context.Context) (DeviceChallenge, error)
	connected func() bool
	clear     func() error
	gate      *config.ExecutionGate
	pending   DeviceChallenge
	next      time.Time
	session   string
}

// NewDeviceLogin 绑定供应商授权协议与配置执行门。
func NewDeviceLogin(start func(context.Context) (DeviceChallenge, error), connected func() bool, clear func() error, gate *config.ExecutionGate) *DeviceLogin {
	return &DeviceLogin{start: start, connected: connected, clear: clear, gate: gate}
}

// Status 查询供应商是否已绑定，以及当前会话发起的授权进度。
func (d *DeviceLogin) Status(session string) LoginStatus {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.status(session)
}
func (d *DeviceLogin) status(session string) LoginStatus {
	if d.pending.Poll != nil && !time.Now().Before(d.pending.Expires) {
		d.reset()
	}
	if d.pending.Poll != nil && d.session == session {
		return LoginStatus{State: "pending", UserCode: d.pending.UserCode}
	}
	if d.connected() {
		return LoginStatus{State: "connected"}
	}
	return LoginStatus{State: "inactive"}
}
func (d *DeviceLogin) reset() { d.pending = DeviceChallenge{}; d.session = ""; d.next = time.Time{} }

// Start 创建或复用当前登录会话的设备授权。
func (d *DeviceLogin) Start(ctx context.Context, session string) (LoginStatus, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if s := d.status(session); s.State == "pending" {
		return s, nil
	}
	challenge, err := d.start(ctx)
	if err != nil {
		return LoginStatus{}, err
	}
	if challenge.Poll == nil || challenge.UserCode == "" || !time.Now().Before(challenge.Expires) {
		return LoginStatus{}, errors.New("invalid device challenge")
	}
	d.pending = challenge
	d.session = session
	d.next = time.Now().Add(challenge.Interval)
	return d.status(session), nil
}

// Check 按供应商间隔查询授权结果，通过会话复核后保存。
func (d *DeviceLogin) Check(ctx context.Context, session string, valid func() bool) (LoginStatus, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.status(session)
	if s.State != "pending" || time.Now().Before(d.next) {
		return s, nil
	}
	release, err := d.gate.BeginUpdate()
	if err != nil {
		return s, err
	}
	defer release()
	save, slow, err := d.pending.Poll(ctx)
	if err != nil {
		d.reset()
		return LoginStatus{}, err
	}
	if slow {
		d.pending.Interval += 5 * time.Second
	}
	d.next = time.Now().Add(d.pending.Interval)
	if save != nil {
		defer d.reset()
		if ctx.Err() != nil || !valid() {
			return LoginStatus{}, errors.New("device authorization session changed")
		}
		if err := save(); err != nil {
			return LoginStatus{}, err
		}
		return LoginStatus{State: "connected"}, nil
	}
	return s, nil
}

// Logout 取消待完成的授权并清除已保存的供应商凭据。
func (d *DeviceLogin) Logout() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	release, err := d.gate.BeginUpdate()
	if err != nil {
		return err
	}
	defer release()
	if err := d.clear(); err != nil {
		return err
	}
	d.reset()
	return nil
}
