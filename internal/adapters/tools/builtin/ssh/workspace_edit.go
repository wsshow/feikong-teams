package ssh

import (
	"context"
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"
	"unicode/utf8"

	"fkteams/internal/app/workspace"
	domain "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
	"github.com/pkg/sftp"
)

// ReplaceText 在同目录独占创建临时文件，经版本和权限检查后原子替换目标。
func (WorkspaceReader) ReplaceText(ctx context.Context, t domain.ReadTarget, name, version string, data []byte, authorize func(func() error) error) error {
	_, err := withWorkspaceSFTP(ctx, t, func(files *sftp.Client) ([]byte, error) {
		return nil, replaceWorkspaceText(files, t.Workspace.Root, name, version, data, authorize)
	})
	return err
}

func replaceWorkspaceText(files *sftp.Client, root, name, version string, data []byte, authorize func(func() error) error) error {
	if _, ok := files.HasExtension("posix-rename@openssh.com"); !ok {
		return errors.New("atomic remote replacement unavailable")
	}
	check := func() error {
		current, err := readWorkspaceFile(files, root, name)
		if err != nil {
			return err
		}
		if !utf8.Valid(current) || workspace.TextVersion(current) != version {
			return workspace.ErrVersionConflict
		}
		return nil
	}
	if err := check(); err != nil {
		return err
	}
	dest := path.Join(root, name)
	info, err := files.Lstat(dest)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("remote file type changed")
	}
	tmp := path.Join(path.Dir(dest), ".fkteams-"+rand.Text())
	file, err := files.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return err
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
		return err
	}
	if err := check(); err != nil {
		return err
	}
	return authorize(func() error { return files.PosixRename(tmp, dest) })
}

// CreateText 先写同目录临时文件，再用硬链接一次性发布；同名目标始终保留。
func (s *browserFiles) CreateText(ctx context.Context, t domain.ReadTarget, name string, data []byte, authorize func(func() error) error) (err error) {
	stop := s.interruptOn(ctx)
	defer stop()
	if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\:") {
		return errors.New("invalid remote file name")
	}
	if _, ok := s.files.HasExtension("hardlink@openssh.com"); !ok {
		return port.ErrAtomicCreateUnavailable
	}
	dest := path.Join(t.Workspace.Root, name)
	parent := path.Dir(dest)
	check := func() error {
		if err := checkWorkspaceRoot(s.files, parent); err != nil {
			return err
		}
		_, err := s.files.Lstat(dest)
		switch {
		case err == nil:
			return fs.ErrExist
		case errors.Is(err, fs.ErrNotExist):
			return nil
		default:
			return err
		}
	}
	if err := check(); err != nil {
		return err
	}
	tmp := path.Join(parent, ".fkteams-"+rand.Text())
	f, err := s.files.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, s.files.Remove(tmp)) }()
	err = f.Chmod(0600)
	if err == nil {
		_, err = f.Write(data)
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err = check(); err != nil {
		return err
	}
	return authorize(func() error { return s.files.Link(tmp, dest) })
}
