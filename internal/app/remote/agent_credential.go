package remote

import (
	"context"
	"errors"
	domain "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
	"slices"
	"time"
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
	c.invalidateProbe("", id)
	for r := range c.active {
		if r.credential == id || slices.ContainsFunc(r.prefix, func(n domain.RouteNodeFacts) bool { return n.CredentialID == id }) {
			r.cancel(port.ErrDenied)
		}
	}
}

// InspectAgentCredential 只检查登记的有效指纹，读取期间若身份变更便丢弃旧结果。
func (c *Catalog) InspectAgentCredential(ctx context.Context, id string) (domain.SignerStatus, error) {
	var zero domain.SignerStatus
	if !resourceID.MatchString(id) {
		return zero, errors.New("invalid credential ID")
	}
	inspector, ok := c.reader.(port.SignerInspector)
	if !ok {
		return zero, errors.New("SSH agent inspection unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	before, err := c.store.AgentCredential(ctx, id)
	if err != nil {
		return zero, err
	}
	if before.Revoked {
		return zero, port.ErrDenied
	}
	status, err := inspector.InspectSigner(ctx, before.Fingerprint)
	if err != nil {
		return zero, err
	}
	after, err := c.store.AgentCredential(ctx, id)
	if err != nil {
		return zero, err
	}
	if after.Revoked || before.Version != after.Version {
		return zero, port.ErrDenied
	}
	status.Version = after.Version
	return status, nil
}
