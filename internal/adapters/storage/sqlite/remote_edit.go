package sqlite

import (
	"context"
	"fkteams/internal/domain/event"
	"fkteams/internal/domain/remote"
)

const remoteEditSchema = `
CREATE TABLE remote_edit_grants (
 workspace_id TEXT NOT NULL, kind TEXT NOT NULL DEFAULT 'user' CHECK(kind='user'), principal TEXT NOT NULL,
 PRIMARY KEY(workspace_id,principal),
 FOREIGN KEY(workspace_id,kind,principal) REFERENCES remote_read_grants(workspace_id,kind,principal) ON DELETE CASCADE
);
PRAGMA user_version=10;`

// SetEditGrant 在已有读取权限上增减交互式文本编辑权限。
func (d *Database) SetEditGrant(ctx context.Context, id, user string, allow bool) error {
	p := remote.Principal{Kind: "user", ID: user}
	sql, action := "DELETE FROM remote_edit_grants WHERE workspace_id=? AND principal=?", event.ActionRemoteRevokeEdit
	if allow {
		sql, action = "INSERT INTO remote_edit_grants(workspace_id,principal) VALUES(?,?) ON CONFLICT DO NOTHING", event.ActionRemoteGrantEdit
	}
	return d.changeResource(ctx, action, id, &p, sql, id, user)
}

// CanEdit 返回独立于读取授权的 Web 编辑权限。
func (d *Database) CanEdit(ctx context.Context, id, user string) (bool, error) {
	var ok bool
	err := d.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM remote_edit_grants WHERE workspace_id=? AND principal=?)", id, user).Scan(&ok)
	return ok, err
}
