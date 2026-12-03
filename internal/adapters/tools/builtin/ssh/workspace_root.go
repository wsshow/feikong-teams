package ssh

import (
	"context"
	"errors"
	"os"
	"path"
	"strings"

	domain "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
	"github.com/pkg/sftp"
)

// checkWorkspaceRoot 检查实际路径分量。部分 SFTP 服务的 RealPath 对不存在的路径也能成功。
func checkWorkspaceRoot(files *sftp.Client, root string) error {
	if !path.IsAbs(root) || path.Clean(root) != root || strings.Contains(root, "\\") {
		return port.ErrRootInvalid
	}
	current := "/"
	for part := range strings.SplitSeq(strings.TrimPrefix(root, "/"), "/") {
		current = path.Join(current, part)
		info, err := files.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			if current != root || root == "/" {
				return port.ErrRootParentMissing
			}
			parent := path.Dir(root)
			canonical, err := files.RealPath(parent)
			if err != nil {
				return err
			}
			if canonical != parent {
				return port.ErrRootInvalid
			}
			return port.ErrRootMissing
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return port.ErrRootInvalid
		}
	}
	canonical, err := files.RealPath(root)
	if err != nil {
		return err
	}
	if canonical != root {
		return port.ErrRootInvalid
	}
	return nil
}

// CreateRoot 使用已登记的 SSH 身份和路线初始化根目录。
func (WorkspaceReader) CreateRoot(ctx context.Context, t domain.ReadTarget, authorize func(func() error) error) error {
	_, err := withWorkspaceSFTP(ctx, t, func(files *sftp.Client) (struct{}, error) {
		return struct{}{}, ensureWorkspaceRoot(files, t.Workspace.Root, authorize)
	})
	return err
}

func (s *browserFiles) CreateRoot(ctx context.Context, t domain.ReadTarget, authorize func(func() error) error) error {
	stop := s.interruptOn(ctx)
	defer stop()
	return ensureWorkspaceRoot(s.files, t.Workspace.Root, authorize)
}

func ensureWorkspaceRoot(files *sftp.Client, root string, authorize func(func() error) error) (err error) {
	defer func() {
		if errors.Is(err, os.ErrPermission) {
			err = port.ErrDirectoryPermission
		}
	}()
	if err = checkWorkspaceRoot(files, root); !errors.Is(err, port.ErrRootMissing) {
		return err
	}
	return authorize(func() error {
		mkdirErr := files.Mkdir(root)
		// 并发创建也可成功，但必须重新确认已存在的对象确实是目标目录。
		if err := checkWorkspaceRoot(files, root); err != nil {
			if mkdirErr != nil && errors.Is(err, port.ErrRootMissing) {
				return mkdirErr
			}
			return err
		}
		return nil
	})
}
