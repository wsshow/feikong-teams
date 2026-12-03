package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"fkteams/internal/domain/remote"
)

const remoteSchema = `
CREATE TABLE remote_hosts (id TEXT PRIMARY KEY NOT NULL, address TEXT NOT NULL);
CREATE TABLE remote_workspaces (id TEXT PRIMARY KEY NOT NULL, host_id TEXT NOT NULL REFERENCES remote_hosts(id) ON DELETE RESTRICT, root TEXT NOT NULL);
CREATE INDEX remote_workspaces_host ON remote_workspaces(host_id);
CREATE TABLE remote_read_grants (
 workspace_id TEXT NOT NULL REFERENCES remote_workspaces(id) ON DELETE CASCADE,
 kind TEXT NOT NULL CHECK (kind IN ('user','agent','client')), principal TEXT NOT NULL,
 PRIMARY KEY(workspace_id,kind,principal)
);
PRAGMA user_version=2;`

// CreateHost 保存新主机。
func (d *Database) CreateHost(ctx context.Context, h remote.Host) error {
	_, err := d.db.ExecContext(ctx, "INSERT INTO remote_hosts(id,address) VALUES(?,?)", h.ID, h.Address)
	return err
}

// Hosts 按 ID 返回所有主机。
func (d *Database) Hosts(ctx context.Context) ([]remote.Host, error) {
	rows, err := d.db.QueryContext(ctx, "SELECT id,address FROM remote_hosts ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []remote.Host{}
	for rows.Next() {
		var h remote.Host
		if err := rows.Scan(&h.ID, &h.Address); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// DeleteHost 删除没有被工作空间引用的主机。
func (d *Database) DeleteHost(ctx context.Context, id string) error {
	return requireDeleted(d.db.ExecContext(ctx, "DELETE FROM remote_hosts WHERE id=?", id))
}

// CreateWorkspace 保存新工作空间。
func (d *Database) CreateWorkspace(ctx context.Context, w remote.Workspace) error {
	_, err := d.db.ExecContext(ctx, "INSERT INTO remote_workspaces(id,host_id,root) VALUES(?,?,?)", w.ID, w.HostID, w.Root)
	return err
}

// DeleteWorkspace 连同外键关联的授权一起删除工作空间。
func (d *Database) DeleteWorkspace(ctx context.Context, id string) error {
	return requireDeleted(d.db.ExecContext(ctx, "DELETE FROM remote_workspaces WHERE id=?", id))
}
func requireDeleted(r sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err == nil && n == 0 {
		return errors.New("remote resource not found")
	}
	return err
}

// SetReadGrant 幂等修改指定主体的授权。
func (d *Database) SetReadGrant(ctx context.Context, id string, p remote.Principal, allow bool) error {
	query := "DELETE FROM remote_read_grants WHERE workspace_id=? AND kind=? AND principal=?"
	if allow {
		query = "INSERT INTO remote_read_grants(workspace_id,kind,principal) VALUES(?,?,?) ON CONFLICT DO NOTHING"
	}
	_, err := d.db.ExecContext(ctx, query, id, p.Kind, p.ID)
	return err
}

// Workspaces 在同一数据库快照中过滤调用链的全部授权。
func (d *Database) Workspaces(ctx context.Context, chain []remote.Principal) ([]remote.Workspace, error) {
	var query strings.Builder
	query.WriteString("SELECT w.id,w.host_id,w.root FROM remote_workspaces w WHERE 1=1")
	args := make([]any, 0, len(chain)*2)
	for _, p := range chain {
		query.WriteString(" AND EXISTS (SELECT 1 FROM remote_read_grants g WHERE g.workspace_id=w.id AND g.kind=? AND g.principal=?)")
		args = append(args, p.Kind, p.ID)
	}
	query.WriteString(" ORDER BY w.id")
	rows, err := d.db.QueryContext(ctx, query.String(), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []remote.Workspace{}
	for rows.Next() {
		var w remote.Workspace
		if err := rows.Scan(&w.ID, &w.HostID, &w.Root); err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}
