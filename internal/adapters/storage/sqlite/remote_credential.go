package sqlite

import (
	"context"
	"fkteams/internal/domain/event"
	"fkteams/internal/domain/remote"
)

const remoteCredentialSchema = `
CREATE TABLE remote_agent_credentials (
 id TEXT PRIMARY KEY NOT NULL,
 fingerprint TEXT NOT NULL,
 version INTEGER NOT NULL CHECK(version>0),
 revoked INTEGER NOT NULL CHECK(revoked IN (0,1))
);
ALTER TABLE remote_read_profiles ADD COLUMN credential_id TEXT REFERENCES remote_agent_credentials(id);
PRAGMA user_version=7;`

// CreateAgentCredential 登记新的公钥指纹引用，禁止覆盖或复用已撤销的 ID。
func (d *Database) CreateAgentCredential(ctx context.Context, id, fingerprint string) error {
	return d.changeResource(ctx, event.ActionRemoteCreateCredential, id, nil, "INSERT INTO remote_agent_credentials VALUES(?,?,1,0)", id, fingerprint)
}

// RotateAgentCredential 比较版本并替换身份，审计与更新同时提交。
func (d *Database) RotateAgentCredential(ctx context.Context, id, fingerprint string, version int64) error {
	return d.changeResource(ctx, event.ActionRemoteRotateCredential, id, nil, "UPDATE remote_agent_credentials SET fingerprint=?,version=version+1 WHERE id=? AND version=? AND revoked=0", fingerprint, id, version)
}

// RevokeAgentCredential 保留引用墓碑，禁止同名凭证恢复原绑定。
func (d *Database) RevokeAgentCredential(ctx context.Context, id string, version int64) error {
	return d.changeResource(ctx, event.ActionRemoteRevokeCredential, id, nil, "UPDATE remote_agent_credentials SET revoked=1,version=version+1 WHERE id=? AND version=? AND revoked=0", id, version)
}

// AgentCredential 根据 ID 读取签名身份的当前版本和状态。
func (d *Database) AgentCredential(ctx context.Context, id string) (remote.AgentCredential, error) {
	var c remote.AgentCredential
	err := d.db.QueryRowContext(ctx, "SELECT id,fingerprint,version,revoked FROM remote_agent_credentials WHERE id=?", id).Scan(&c.ID, &c.Fingerprint, &c.Version, &c.Revoked)
	return c, err
}
