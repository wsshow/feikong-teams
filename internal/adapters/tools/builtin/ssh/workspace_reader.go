package ssh

import (
	"cmp"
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
	"unicode"
	"unicode/utf8"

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
func withWorkspaceSFTP[T any](ctx context.Context, t domain.ReadTarget, action func(*sftp.Client) (T, error)) (T, error) {
	var zero T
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
			return zero, errors.New("workspace route authentication failed")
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
		return zero, err
	}
	defer files.Close()
	return action(files)
}

func resolveWorkspacePath(files *sftp.Client, root, name string) (string, error) {
	// 校验远端命名空间中的根和已有分量，服务端受限账号提供并发外部修改时的隔离。
	canonical, err := files.RealPath(root)
	if err != nil {
		return "", err
	}
	if canonical != root {
		return "", errors.New("workspace root is not canonical on server")
	}
	if name == "" {
		return root, nil
	}
	current := root
	for _, part := range strings.Split(name, "/") {
		if part == "" || part == "." || part == ".." || strings.ContainsAny(part, "\\:") {
			return "", errors.New("invalid remote path component")
		}
		current = path.Join(current, part)
		info, err := files.Lstat(current)
		if err != nil {
			return "", err
		}
		if !info.IsDir() && !info.Mode().IsRegular() {
			return "", errors.New("remote file type not allowed")
		}
	}
	return current, nil
}

// ListDirectory 只列出工作空间内当前层级的目录和普通文件，并按名称分页。
func (WorkspaceReader) ListDirectory(ctx context.Context, t domain.ReadTarget, name, after string) (*domain.DirectoryPage, error) {
	return withWorkspaceSFTP(ctx, t, func(files *sftp.Client) (*domain.DirectoryPage, error) {
		return listWorkspaceDirectory(ctx, files, t.Workspace.Root, name, after)
	})
}

func listWorkspaceDirectory(ctx context.Context, files *sftp.Client, root, name, after string) (_ *domain.DirectoryPage, err error) {
	defer func() {
		switch {
		case errors.Is(err, os.ErrPermission):
			err = port.ErrDirectoryPermission
		case name != "" && errors.Is(err, os.ErrNotExist):
			err = port.ErrDirectoryMissing
		}
	}()
	dir := root
	if name == "" {
		if err := checkWorkspaceRoot(files, root); err != nil {
			return nil, err
		}
	} else {
		dir, err = resolveWorkspacePath(files, root, name)
		if err != nil {
			return nil, err
		}
		info, err := files.Lstat(dir)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, errors.New("expected remote directory")
		}
	}
	items, err := files.ReadDirContext(ctx, dir)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(items, func(a, b os.FileInfo) int { return cmp.Compare(a.Name(), b.Name()) })
	page := &domain.DirectoryPage{Entries: []domain.DirectoryEntry{}}
	for _, item := range items {
		n := item.Name()
		if n <= after || !utf8.ValidString(n) || strings.ContainsAny(n, "/\\:") || strings.IndexFunc(n, unicode.IsControl) >= 0 || len(path.Join(name, n)) > 4096 || (!item.IsDir() && !item.Mode().IsRegular()) {
			continue
		}
		if len(page.Entries) == 200 {
			page.Next = page.Entries[len(page.Entries)-1].Name
			break
		}
		page.Entries = append(page.Entries, domain.DirectoryEntry{Name: n, Directory: item.IsDir(), Size: item.Size(), Modified: item.ModTime().Unix()})
	}
	return page, nil
}

func readWorkspaceFile(files *sftp.Client, root, name string) ([]byte, error) {
	if name == "" {
		return nil, errors.New("empty file name")
	}
	current, err := resolveWorkspacePath(files, root, name)
	if err != nil {
		return nil, err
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
	if !info.Mode().IsRegular() {
		return nil, errors.New("remote file is not regular")
	}
	if info.Size() > limit {
		return nil, port.ErrFileTooLarge
	}
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, port.ErrFileTooLarge
	}
	return data, nil
}
