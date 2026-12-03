package remote

import (
	"context"
	"errors"
	port "fkteams/internal/ports/remote"
)

// CreateAgentCredential 保存本机 SSH Agent 中某个身份的公钥指纹。
func (c *Catalog) CreateAgentCredential(ctx context.Context, id, fp string) error {
	if !resourceID.MatchString(id) || !validFingerprint(fp) {
		return errors.New("invalid credential ID or public fingerprint")
	}
	return c.store.CreateAgentCredential(ctx, id, fp)
}

// RotateAgentCredential 更新指定版本的凭证并中止旧身份的在途读取。
func (c *Catalog) RotateAgentCredential(ctx context.Context, id, fp string, version int64) error {
	if !resourceID.MatchString(id) || !validFingerprint(fp) || version < 1 {
		return errors.New("invalid credential rotation")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.store.RotateAgentCredential(ctx, id, fp, version); err != nil {
		return err
	}
	c.cancelCredentialReads(id)
	return nil
}

// RevokeAgentCredential 永久撤销指定引用及其活动读取。
func (c *Catalog) RevokeAgentCredential(ctx context.Context, id string, version int64) error {
	if !resourceID.MatchString(id) || version < 1 {
		return errors.New("invalid credential revocation")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.store.RevokeAgentCredential(ctx, id, version); err != nil {
		return err
	}
	c.cancelCredentialReads(id)
	return nil
}

func (c *Catalog) cancelCredentialReads(id string) {
	for r := range c.active {
		if r.credential == id {
			r.cancel(port.ErrDenied)
		}
	}
}
