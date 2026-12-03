package ssh

import (
	"context"
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"path"
	"regexp"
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
	return replaceWorkspaceFile(files, root, name, version, data, true, authorize)
}

func (s *browserFiles) ReplaceFile(ctx context.Context, t domain.ReadTarget, name, version string, data []byte, authorize func(func() error) error) error {
	stop := s.interruptOn(ctx)
	defer stop()
	return replaceWorkspaceFile(s.files, t.Workspace.Root, name, version, data, false, authorize)
}

func replaceWorkspaceFile(files *sftp.Client, root, name, version string, data []byte, textOnly bool, authorize func(func() error) error) error {
	if _, ok := files.HasExtension("posix-rename@openssh.com"); !ok {
		return errors.New("atomic remote replacement unavailable")
	}
	check := func() error {
		current, err := readWorkspaceFile(files, root, name)
		if err != nil {
			return err
		}
		if textOnly && !utf8.Valid(current) || workspace.TextVersion(current) != version {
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

// CreateFile 先写同目录临时文件，再用硬链接一次性发布；同名目标始终保留。
func (s *browserFiles) CreateFile(ctx context.Context, t domain.ReadTarget, name string, data []byte, authorize func(func() error) error) (err error) {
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

// UploadTarget 返回服务器认证后的身份，上传续传时逐项核对。
func (s *browserFiles) UploadTarget(t domain.ReadTarget, name string) domain.UploadTarget {
	return domain.UploadTarget{Workspace: t.Workspace, Path: name, Address: t.Address, Fingerprint: s.link.verifiedHostKey, User: s.link.client.User()}
}

var uploadPartID = regexp.MustCompile(`^[A-Z2-7]{26,64}$`)

// RemoveUploadPart 仅清理上传专用的随机分块名，逐层拒绝链接。
func (s *browserFiles) RemoveUploadPart(ctx context.Context, t domain.ReadTarget, name, id string, index int) error {
	if !uploadPartID.MatchString(id) || !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\:") || index < 0 || index >= domain.MaxUploadParts {
		return errors.New("invalid upload part")
	}
	stop := s.interruptOn(ctx)
	defer stop()
	parent := path.Join(t.Workspace.Root, path.Dir(name))
	if err := checkWorkspaceRoot(s.files, parent); err != nil {
		return err
	}
	part := path.Join(t.Workspace.Root, domain.UploadPartPath(name, id, index))
	info, err := s.files.Lstat(part)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("invalid upload part type")
	}
	return s.files.Remove(part)
}

// CreateDirectory 在已存在且经过校验的父目录下创建单层目录。
func (s *browserFiles) CreateDirectory(ctx context.Context, t domain.ReadTarget, name string, authorize func(func() error) error) error {
	if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "\\:") {
		return errors.New("invalid directory name")
	}
	stop := s.interruptOn(ctx)
	defer stop()
	dest := path.Join(t.Workspace.Root, name)
	return authorize(func() error {
		if err := checkWorkspaceRoot(s.files, path.Dir(dest)); err != nil {
			return err
		}
		if err := s.files.Mkdir(dest); err != nil {
			return err
		}
		return checkWorkspaceRoot(s.files, dest)
	})
}
