package ssh

import (
	"context"
	"crypto/rand"
	"errors"
	"os"
	"path"
	"unicode/utf8"

	"fkteams/internal/app/workspace"
	domain "fkteams/internal/domain/remote"
	"github.com/pkg/sftp"
)

// ReplaceText 在同目录独占创建临时文件，经版本和权限检查后原子替换目标。
func (WorkspaceReader) ReplaceText(ctx context.Context, t domain.ReadTarget, name, version string, data []byte, authorize func(func() error) error) error {
	_, err := withWorkspaceSFTP(ctx, t, func(files *sftp.Client) ([]byte, error) {
		if _, ok := files.HasExtension("posix-rename@openssh.com"); !ok {
			return nil, errors.New("atomic remote replacement unavailable")
		}
		check := func() error {
			current, err := readWorkspaceFile(files, t.Workspace.Root, name)
			if err != nil {
				return err
			}
			if !utf8.Valid(current) || workspace.TextVersion(current) != version {
				return workspace.ErrVersionConflict
			}
			return nil
		}
		if err := check(); err != nil {
			return nil, err
		}
		dest := path.Join(t.Workspace.Root, name)
		info, err := files.Lstat(dest)
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			return nil, errors.New("remote file type changed")
		}
		tmp := path.Join(path.Dir(dest), ".fkteams-"+rand.Text())
		file, err := files.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
		if err != nil {
			return nil, err
		}
		defer files.Remove(tmp)
		err = file.Chmod(0600)
		if err == nil {
			_, err = file.Write(data)
		}
		if err == nil {
			err = file.Chmod(info.Mode().Perm())
		}
		if err = errors.Join(err, file.Close()); err != nil {
			return nil, err
		}
		if err := check(); err != nil {
			return nil, err
		}
		return nil, authorize(func() error { return files.PosixRename(tmp, dest) })
	})
	return err
}
