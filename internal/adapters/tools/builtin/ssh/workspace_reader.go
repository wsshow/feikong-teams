package ssh

import (
	"context"
	"errors"
	port "fkteams/internal/ports/remote"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	domain "fkteams/internal/domain/remote"
	"github.com/pkg/sftp"
	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// WorkspaceReader 使用管理员固定的主机密钥及本机 SSH Agent 身份进行只读 SFTP 访问。
type WorkspaceReader struct{}

func openReadAgent(ctx context.Context) (net.Conn, func(), error) {
	socket := os.Getenv("SSH_AUTH_SOCK")
	if socket == "" {
		return nil, nil, errors.New("SSH agent socket unavailable")
	}
	dialer := net.Dialer{}
	conn, err := dialer.DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, nil, fmt.Errorf("connect to SSH agent: %w", err)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	return conn, func() { stop(); _ = conn.Close() }, nil
}

// InspectSigner 匹配一个已登记的公钥指纹，不签名、不拨号目标主机。
func (WorkspaceReader) InspectSigner(ctx context.Context, fp string) (domain.SignerStatus, error) {
	conn, closeAgent, err := openReadAgent(ctx)
	if err != nil {
		return domain.SignerStatus{}, err
	}
	defer closeAgent()
	keys, err := agent.NewClient(conn).List()
	if err != nil {
		return domain.SignerStatus{}, err
	}
	for _, key := range keys {
		if gossh.FingerprintSHA256(key) == fp {
			return domain.SignerStatus{Loaded: true, Algorithm: key.Type()}, nil
		}
	}
	return domain.SignerStatus{}, nil
}

// ReadFile 从远端工作空间中读取至多 1 MiB 的普通文件。
func (WorkspaceReader) ReadFile(ctx context.Context, t domain.ReadTarget, name string) ([]byte, error) {
	if len(t.Prefix) > 0 {
		return withWorkspaceSFTP(ctx, t, func(files *sftp.Client) ([]byte, error) { return readWorkspaceFile(files, t.Workspace.Root, name) })
	}
	conn, closeAgent, err := openReadAgent(ctx)
	if err != nil {
		return nil, err
	}
	defer closeAgent()
	signers, err := agent.NewClient(conn).Signers()
	if err != nil {
		return nil, fmt.Errorf("list SSH agent identities: %w", err)
	}
	var identity gossh.Signer
	for _, s := range signers {
		if gossh.FingerprintSHA256(s.PublicKey()) == t.Profile.Identity {
			identity = s
			break
		}
	}
	if identity == nil {
		return nil, errors.New("configured SSH identity unavailable")
	}
	cfg := gossh.ClientConfig{User: t.Profile.Username, Auth: []gossh.AuthMethod{gossh.PublicKeys(identity)}, HostKeyCallback: func(_ string, _ net.Addr, key gossh.PublicKey) error {
		if gossh.FingerprintSHA256(key) != t.Profile.HostKey {
			return errors.New("untrusted SSH host key")
		}
		return nil
	}}
	dialer := net.Dialer{}
	raw, err := dialer.DialContext(ctx, "tcp", t.Address)
	if err != nil {
		return nil, err
	}
	defer raw.Close()
	stopSSH := context.AfterFunc(ctx, func() { _ = raw.Close() })
	defer stopSSH()
	transport, chans, requests, err := gossh.NewClientConn(raw, t.Address, &cfg)
	if err != nil {
		return nil, fmt.Errorf("authenticate SFTP connection: %w", err)
	}
	client := gossh.NewClient(transport, chans, requests)
	defer client.Close()
	files, err := sftp.NewClient(client)
	if err != nil {
		return nil, fmt.Errorf("open SFTP subsystem: %w", err)
	}
	defer files.Close()
	return readWorkspaceFile(files, t.Workspace.Root, name)
}

// 已发布的工作空间使用逐跳登记的只读签名身份，连接随本次读取释放。
func withWorkspaceSFTP(ctx context.Context, t domain.ReadTarget, action func(*sftp.Client) ([]byte, error)) ([]byte, error) {
	nodes := append(slices.Clone(t.Prefix), domain.RouteNodeFacts{ID: t.Workspace.HostID, Address: t.Address, Username: t.Profile.Username, HostKey: t.Profile.HostKey, Identity: t.Profile.Identity})
	var upstream probeLink
	var root *probeRoot
	defer func() {
		if root != nil {
			_ = root.conn.Close()
		}
	}()
	for i, n := range nodes {
		hop, done := context.WithTimeout(ctx, 8*time.Second)
		l, status := authenticateProbeHop(hop, n, upstream, port.ProbeLogin{})
		done()
		if status != "verified" {
			return nil, errors.New("workspace route authentication failed")
		}
		if i == 0 {
			root = l.root
			stop := context.AfterFunc(ctx, func() { _ = root.conn.Close() })
			defer stop()
		}
		upstream = l
	}
	files, err := sftp.NewClient(upstream.client)
	if err != nil {
		return nil, err
	}
	defer files.Close()
	return action(files)
}

func readWorkspaceFile(files *sftp.Client, root, name string) ([]byte, error) {
	// 校验远端命名空间中的根和已有分量，服务端受限账号提供并发外部修改时的隔离。
	canonical, err := files.RealPath(root)
	if err != nil {
		return nil, err
	}
	if canonical != root {
		return nil, errors.New("workspace root is not canonical on server")
	}
	current := root
	for _, part := range strings.Split(name, "/") {
		if part == "" || part == "." || part == ".." || strings.ContainsAny(part, "\\:") {
			return nil, errors.New("invalid remote path component")
		}
		current = path.Join(current, part)
		info, err := files.Lstat(current)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return nil, errors.New("remote file type not allowed")
		}
	}
	const limit int64 = 1 << 20
	file, err := files.Open(current)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errors.New("remote file exceeds read limits")
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("remote file exceeds read limits")
	}
	return data, nil
}
