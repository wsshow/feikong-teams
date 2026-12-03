package ssh

import (
	"context"
	"strings"
	"time"

	domain "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"

	"github.com/pkg/sftp"
)

// ConnectFiles 在主机校验和密码认证完成后打开 SFTP，后续请求只复用连接。
func (ManualProbe) ConnectFiles(ctx context.Context, n domain.RouteNodeFacts, password []byte) (port.BrowserFiles, domain.ProbeStep) {
	link, status := authenticateProbeHop(ctx, n, probeLink{}, port.ProbeLogin{Kind: "password", Secret: password})
	step := domain.ProbeStep{ID: n.ID, Status: status, OfferedHostKey: link.offeredHostKey}
	if status != "verified" {
		return nil, step
	}
	stop := context.AfterFunc(ctx, func() { _ = link.raw.Close() })
	files, err := sftp.NewClient(link.client)
	stop()
	if err != nil || ctx.Err() != nil {
		_ = link.raw.Close()
		step.Status = "sftp_unavailable"
		return nil, step
	}
	s := &browserFiles{link: link, files: files, done: make(chan struct{})}
	go func() {
		_ = files.Wait()
		s.Close()
		close(s.done)
	}()
	return s, step
}

type browserFiles struct {
	link  probeLink
	files *sftp.Client
	done  chan struct{}
}

func (s *browserFiles) Close()                { _ = s.link.raw.Close() }
func (s *browserFiles) Done() <-chan struct{} { return s.done }

// 目录读取支持取消；仍阻塞在不支持取消的 SFTP 操作上时关闭底层连接。
func (s *browserFiles) interruptOn(ctx context.Context) func() {
	finished := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		timer := time.NewTimer(250 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-finished:
		case <-timer.C:
			s.Close()
		}
	})
	return func() {
		close(finished)
		stop()
	}
}
func (s *browserFiles) ReadFile(ctx context.Context, t domain.ReadTarget, name string) ([]byte, error) {
	stop := s.interruptOn(ctx)
	defer stop()
	return readWorkspaceFile(s.files, t.Workspace.Root, name)
}
func (s *browserFiles) ListDirectory(ctx context.Context, t domain.ReadTarget, name, after string) (*domain.DirectoryPage, error) {
	stop := s.interruptOn(ctx)
	defer stop()
	return listWorkspaceDirectory(ctx, s.files, t.Workspace.Root, name, after)
}
func (s *browserFiles) ReplaceText(ctx context.Context, t domain.ReadTarget, name, version string, data []byte, authorize func(func() error) error) error {
	stop := s.interruptOn(ctx)
	defer stop()
	return replaceWorkspaceText(s.files, t.Workspace.Root, name, version, data, authorize)
}

// HostInfo 复用已认证的 SSH 连接。远端仅支持 SFTP 时仍返回账号及可获取的磁盘容量。
func (s *browserFiles) HostInfo(ctx context.Context, target domain.ReadTarget) (*domain.HostInfo, error) {
	stop := s.interruptOn(ctx)
	defer stop()
	if err := checkWorkspaceRoot(s.files, target.Workspace.Root); err != nil {
		return nil, err
	}
	info := &domain.HostInfo{Workspace: target.Workspace, User: s.link.client.User()}
	if stats, err := s.files.StatVFS(target.Workspace.Root); err == nil {
		info.Disk = &domain.DiskSpace{TotalBytes: stats.TotalSpace(), AvailableBytes: stats.Frsize * stats.Bavail}
	}
	client := SshClient{sshClient: s.link.client}
	output, truncated, err := client.RunContext(ctx, "uptime", 1024)
	if err == nil && !truncated {
		info.Uptime = strings.TrimSpace(string(output))
	}
	return info, ctx.Err()
}
