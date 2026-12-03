package sqlite

import (
	"context"
	"fkteams/internal/domain/event"
	"fkteams/internal/domain/remote"
)

const probeVaultSchema = `
CREATE TABLE remote_probe_vault (
 host_id TEXT PRIMARY KEY REFERENCES remote_hosts(id) ON DELETE CASCADE,
 username TEXT NOT NULL, host_key TEXT NOT NULL, kind TEXT NOT NULL CHECK(kind IN ('password','private_key')),
 host_algorithm TEXT NOT NULL, revision TEXT NOT NULL, sealed BLOB NOT NULL, key_digest BLOB NOT NULL CHECK(length(key_digest)=32)
);
PRAGMA user_version=8;`

// SaveSealedLogin 仅保存密文，使用原修订号防止覆盖并发修改。
func (d *Database) SaveSealedLogin(ctx context.Context, p remote.VaultProfile, sealed []byte, digest [32]byte, expected string) error {
	if expected == "" {
		return d.changeResource(ctx, event.ActionRemoteSaveVault, p.HostID, nil, `INSERT INTO remote_probe_vault SELECT ?,?,?,?,?,?,?,? WHERE NOT EXISTS (SELECT 1 FROM remote_probe_vault WHERE key_digest<>?)`, p.HostID, p.Username, p.HostKey, p.Kind, p.HostAlgorithm, p.Revision, sealed, digest[:], digest[:])
	}
	return d.changeResource(ctx, event.ActionRemoteSaveVault, p.HostID, nil, "UPDATE remote_probe_vault SET username=?,host_key=?,kind=?,host_algorithm=?,revision=?,sealed=? WHERE host_id=? AND revision=? AND key_digest=?", p.Username, p.HostKey, p.Kind, p.HostAlgorithm, p.Revision, sealed, p.HostID, expected, digest[:])
}

// SealedLogin 只读取预期修订的密文。
func (d *Database) SealedLogin(ctx context.Context, id, rev string) ([]byte, error) {
	var sealed []byte
	err := d.db.QueryRowContext(ctx, "SELECT sealed FROM remote_probe_vault WHERE host_id=? AND revision=?", id, rev).Scan(&sealed)
	return sealed, err
}

// DeleteSealedLogin 原子删除指定版本的密文并记录审计。
func (d *Database) DeleteSealedLogin(ctx context.Context, id, rev string) error {
	return d.changeResource(ctx, event.ActionRemoteDeleteVault, id, nil, "DELETE FROM remote_probe_vault WHERE host_id=? AND revision=?", id, rev)
}
