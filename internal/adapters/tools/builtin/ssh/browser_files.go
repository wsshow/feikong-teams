package ssh

import (
	"context"
	"errors"
	"io"
	"path"
	"strings"
	"time"

	domain "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"

	"github.com/pkg/sftp"
	gossh "golang.org/x/crypto/ssh"
)

// ConnectFiles 逐跳认证，并在目标 SSH 连接上打开文件与终端共用的会话。
func (p ManualProbe) ConnectFiles(ctx context.Context, nodes []domain.RouteNodeFacts, logins map[string]port.ProbeLogin) (port.BrowserFiles, domain.ProbeResult) {
	steps := make([]domain.ProbeStep, len(nodes))
	for i, n := range nodes {
		steps[i] = domain.ProbeStep{ID: n.ID, Status: "skipped"}
	}
	last := len(nodes) - 1
	result := domain.ProbeResult{Prefix: steps[:last], Targets: steps[last:]}
	var link probeLink
	timeout := p.hopTimeout
	if timeout <= 0 {
		timeout = 8 * time.Second
	}
	for i, n := range nodes {
		hop, cancel := context.WithTimeout(ctx, timeout)
		next, status := authenticateProbeHop(hop, n, link, logins[n.ID])
		cancel()
		steps[i].Status = status
		steps[i].OfferedHostKey = next.offeredHostKey
		if status != "verified" {
			if link.root != nil {
				_ = link.root.conn.Close()
			}
			return nil, result
		}
		steps[i].VerifiedHostKey = next.verifiedHostKey
		link = next
	}
	stop := context.AfterFunc(ctx, func() { _ = link.root.conn.Close() })
	files, err := sftp.NewClient(link.client)
	stop()
	if err != nil || ctx.Err() != nil {
		_ = link.root.conn.Close()
		steps[last].Status = "sftp_unavailable"
		return nil, result
	}
	s := &browserFiles{link: link, files: files, done: make(chan struct{})}
	go func() { _ = files.Wait(); s.Close(); close(s.done) }()
	return s, result
}

type browserFiles struct {
	monitor commandMonitor
	outputs outputCache
	link    probeLink
	files   *sftp.Client
	done    chan struct{}
}

func (s *browserFiles) Close()                { _ = s.link.root.conn.Close() }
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
func (s *browserFiles) Stat(ctx context.Context, t domain.ReadTarget, name string) (*domain.DirectoryEntry, error) {
	stop := s.interruptOn(ctx)
	defer stop()
	if err := checkWorkspaceRoot(s.files, t.Workspace.Root); err != nil {
		return nil, err
	}
	resolved, err := resolveWorkspacePath(s.files, t.Workspace.Root, name)
	if err != nil {
		return nil, err
	}
	info, err := s.files.Lstat(resolved)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		return nil, errors.New("remote file type not allowed")
	}
	return &domain.DirectoryEntry{Name: path.Base(resolved), Directory: info.IsDir(), Size: info.Size(), Modified: info.ModTime().Unix()}, nil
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
func (s *browserFiles) HostInfo(ctx context.Context, target domain.ReadTarget, detail string) (*domain.HostInfo, error) {
	stop := s.interruptOn(ctx)
	defer stop()
	var command string
	switch detail {
	case "":
	case "metrics":
	case "system":
		command = "uname -srm"
	case "processes":
		command = "ps -e -o pid=,comm="
	case "services":
		command = "systemctl list-units --type=service --all --no-pager --no-legend --plain"
	default:
		return nil, errors.New("unknown host detail")
	}
	info := &domain.HostInfo{HostID: target.Workspace.HostID, User: s.link.client.User()}
	// 根目录只用于读取该文件系统的容量；主机级查询不依赖目录存在。
	if checkWorkspaceRoot(s.files, target.Workspace.Root) == nil {
		if stats, err := s.files.StatVFS(target.Workspace.Root); err == nil {
			info.Disk = &domain.DiskSpace{TotalBytes: stats.TotalSpace(), AvailableBytes: stats.Frsize * stats.Bavail}
		}
	}
	output, truncated, err := s.observeCommand(ctx, target.Workspace, "uptime", 1024)
	if err == nil && !truncated {
		info.Uptime = strings.TrimSpace(string(output))
	}
	if detail == "metrics" {
		info.Metrics = s.systemMetrics(ctx, target.Workspace)
		info.DetailUnavailable = info.Metrics.Load == nil && info.Metrics.Memory == nil && info.Disk == nil
	}
	if command != "" && ctx.Err() == nil {
		raw, cut, err := s.observeCommand(ctx, target.Workspace, command, outputCaptureBytes)
		info.DetailUnavailable = err != nil
		if err == nil {
			page := s.outputs.capture(target.Workspace, raw, cut)
			info.OutputContinuation = page.OutputContinuation
			info.DetailTruncated = cut || page.NextPage != nil
			value := strings.TrimSpace(page.Output)
			if value != "" {
				switch detail {
				case "system":
					info.System = value
				case "processes":
					info.Processes = strings.Split(value, "\n")
				case "services":
					info.Services = strings.Split(value, "\n")
				}
			}
		}
	}
	return info, ctx.Err()
}

// FileCapabilities 读取当前 SFTP 握手实际报告的扩展。
func (s *browserFiles) FileCapabilities() domain.FileCapabilities {
	_, create := s.files.HasExtension("hardlink@openssh.com")
	_, replace := s.files.HasExtension("posix-rename@openssh.com")
	_, stats := s.files.HasExtension("statvfs@openssh.com")
	return domain.FileCapabilities{ServiceQueries: domain.ServiceQueries(), DiagnosticCommands: domain.DiagnosticCommands(), AtomicCreate: create, AtomicReplace: replace, DiskStats: stats}
}

// ReadBlock 在固定工作空间内读取已存在的普通文件，并核对读取前后的属性。
func (s *browserFiles) ReadBlock(ctx context.Context, t domain.ReadTarget, name string, offset int64, length int) (*domain.FileBlock, error) {
	if offset < 0 || length < 0 || length > 1<<20 {
		return nil, errors.New("invalid download range")
	}
	stop := s.interruptOn(ctx)
	defer stop()
	if err := checkWorkspaceRoot(s.files, t.Workspace.Root); err != nil {
		return nil, err
	}
	resolved, err := resolveWorkspacePath(s.files, t.Workspace.Root, name)
	if err != nil {
		return nil, err
	}
	f, err := s.files.Open(resolved)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || offset > info.Size() {
		return nil, errors.New("invalid download source")
	}
	size := min(int64(length), info.Size()-offset)
	block := &domain.FileBlock{Snapshot: domain.FileSnapshot{Workspace: t.Workspace, Address: t.Address, Fingerprint: s.link.verifiedHostKey, User: s.link.client.User(), Size: info.Size(), Modified: info.ModTime().Unix()}, Data: make([]byte, size)}
	if size == 0 {
		return block, nil
	}
	if _, err := io.ReadFull(io.NewSectionReader(f, offset, size), block.Data); err != nil {
		return nil, err
	}
	now, err := f.Stat()
	if err != nil || now.Size() != info.Size() || !now.ModTime().Equal(info.ModTime()) {
		return nil, errors.New("source changed during download")
	}
	return block, nil
}

// RunCommand 在已有连接中打开单次 exec 通道，将命令退出与传输错误分开。
func (s *browserFiles) RunCommand(ctx context.Context, target domain.ReadTarget, command domain.ManagedCommand) (*domain.CommandResult, error) {
	line := command.Line()
	if line == "" || isDangerous(line) {
		return nil, port.ErrDenied
	}
	stop := s.interruptOn(ctx)
	defer stop()
	raw, truncated, err := s.observeCommand(ctx, target.Workspace, line, outputCaptureBytes)
	var exited *gossh.ExitError
	code := 0
	if err != nil {
		if !errors.As(err, &exited) {
			return nil, err
		}
		code = exited.ExitStatus()
	}
	page := s.outputs.capture(target.Workspace, raw, truncated)
	return &domain.CommandResult{OutputContinuation: page.OutputContinuation, Output: page.Output, ExitCode: code, Truncated: truncated || page.NextPage != nil}, nil
}

// ReadOutput 只返回当前连接的快照；后续页沿用同一工作空间的授权。
func (s *browserFiles) ReadOutput(w domain.Workspace, cursor domain.OutputCursor) (*domain.OutputPage, error) {
	return s.outputs.read(w, cursor)
}
