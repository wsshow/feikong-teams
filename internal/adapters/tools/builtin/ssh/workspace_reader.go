package ssh

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"strings"

	domain "fkteams/internal/domain/remote"
	"github.com/pkg/sftp"
	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

// WorkspaceReader 使用管理员固定的主机密钥及本机 SSH Agent 身份进行只读 SFTP 访问。
type WorkspaceReader struct{}

// ReadFile 从远端工作空间中读取至多 1 MiB 的普通文件。
func (WorkspaceReader) ReadFile(ctx context.Context, t domain.ReadTarget, name string) ([]byte, error) {
	socket := os.Getenv("SSH_AUTH_SOCK")
	if socket == "" {
		return nil, errors.New("SSH agent socket unavailable")
	}
	dialer := net.Dialer{}
	conn, err := dialer.DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, fmt.Errorf("connect to SSH agent: %w", err)
	}
	defer conn.Close()
	stopAgent := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopAgent()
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
