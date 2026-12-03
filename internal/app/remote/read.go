package remote

import (
	"context"
	"encoding/base64"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"time"
	"unicode"

	domain "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
)

type fileRead struct {
	workspace, host string
	chain           []domain.Principal
	cancel          context.CancelCauseFunc
}

// ErrReadCapacity 表示实例的并发读取名额已满。
var ErrReadCapacity = errors.New("remote read capacity reached")

// ErrInvalidPath 表示目标不是有效的相对文件路径。
var ErrInvalidPath = errors.New("invalid workspace-relative file path")

// SetReadProfile 更换主机信任或认证身份时中断使用旧身份的读取。
func (c *Catalog) SetReadProfile(ctx context.Context, host string, p domain.ReadProfile) error {
	if !resourceID.MatchString(host) || p.Username == "" || len(p.Username) > 255 || strings.TrimSpace(p.Username) != p.Username || strings.IndexFunc(p.Username, unicode.IsControl) >= 0 {
		return errors.New("invalid SSH login identity")
	}
	for _, fp := range []string{p.HostKey, p.Identity} {
		raw, ok := strings.CutPrefix(fp, "SHA256:")
		digest, err := base64.RawStdEncoding.Strict().DecodeString(raw)
		if !ok || err != nil || len(digest) != 32 {
			return errors.New("expected SHA256 SSH fingerprint")
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.store.SetReadProfile(ctx, host, p); err != nil {
		return err
	}
	for r := range c.active {
		if r.host == host {
			r.cancel(port.ErrDenied)
		}
	}
	return nil
}

// ReadFile 在固定工作空间和已验证的主体链下读取有限大小的普通文件。
func (c *Catalog) ReadFile(ctx context.Context, chain []domain.Principal, id, name string) ([]byte, error) {
	if !validChain(chain) || !resourceID.MatchString(id) {
		return nil, port.ErrDenied
	}
	if !fs.ValidPath(name) || name == "." || len(name) > 4096 || strings.ContainsAny(name, "\\:") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return nil, ErrInvalidPath
	}
	if c.reader == nil {
		return nil, errors.New("remote file reader unavailable")
	}
	ctx, timeout := context.WithTimeout(ctx, 30*time.Second)
	defer timeout()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	c.mu.Lock()
	target, err := c.store.ReadTarget(ctx, id, chain)
	if err != nil {
		c.mu.Unlock()
		return nil, err
	}
	if len(c.active) >= 32 {
		c.mu.Unlock()
		return nil, ErrReadCapacity
	}
	r := &fileRead{workspace: id, host: target.Workspace.HostID, chain: slices.Clone(chain), cancel: cancel}
	c.active[r] = struct{}{}
	c.mu.Unlock()

	data, err := c.reader.ReadFile(ctx, target, name)
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.active, r)
	if cause := context.Cause(ctx); cause != nil {
		return nil, cause
	}
	if err != nil {
		return nil, err
	}
	return data, nil
}
