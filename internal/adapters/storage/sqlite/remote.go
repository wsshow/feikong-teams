package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fkteams/internal/domain/event"
	"strings"

	"fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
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
	return d.changeResource(ctx, event.ActionRemoteCreateHost, h.ID, nil, "INSERT INTO remote_hosts(id,address) VALUES(?,?)", h.ID, h.Address)
}

// UpdateHostAddress 仅在编辑时读到的旧地址仍然有效时更新。
func (d *Database) UpdateHostAddress(ctx context.Context, id, previous, address string) error {
	return d.changeResource(ctx, event.ActionRemoteUpdateHost, id, nil, "UPDATE remote_hosts SET address=? WHERE id=? AND address=?", address, id, previous)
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
	return d.changeResource(ctx, event.ActionRemoteDeleteHost, id, nil, "DELETE FROM remote_hosts WHERE id=?", id)
}

// RemoveConnection 在同一事务中核对并移除用户确认的登记。未确认的工作空间或路线由外键保护。
func (d *Database) RemoveConnection(ctx context.Context, h remote.Host, spaces []remote.Workspace) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	remove := func(action, id, query string, args ...any) error {
		result, err := tx.ExecContext(ctx, query, args...)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return errors.New("remote catalog changed since confirmation")
		}
		return writeRemoteAudit(ctx, tx, remote.AuditEntry{Action: action, Resource: id, Actors: []remote.Principal{port.AdminAuditActor(ctx)}, Outcome: "ok"})
	}
	for _, w := range spaces {
		if err := remove(event.ActionRemoteDeleteWorkspace, w.ID, "DELETE FROM remote_workspaces WHERE id=? AND host_id=? AND root=?", w.ID, h.ID, w.Root); err != nil {
			return err
		}
	}
	if err := remove(event.ActionRemoteDeleteHost, h.ID, "DELETE FROM remote_hosts WHERE id=? AND address=?", h.ID, h.Address); err != nil {
		return err
	}
	return tx.Commit()
}

// CreateWorkspace 原子保存工作空间、可选的首位读取者及对应的审计记录。
func (d *Database) CreateWorkspace(ctx context.Context, w remote.Workspace, reader *remote.Principal) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "INSERT INTO remote_workspaces(id,host_id,root) VALUES(?,?,?)", w.ID, w.HostID, w.Root); err != nil {
		return err
	}
	entry := remote.AuditEntry{Action: event.ActionRemoteCreateWorkspace, Resource: w.ID, Actors: []remote.Principal{port.AdminAuditActor(ctx)}, Outcome: "ok"}
	if err := writeRemoteAudit(ctx, tx, entry); err != nil {
		return err
	}
	if reader != nil {
		if _, err := tx.ExecContext(ctx, "INSERT INTO remote_read_grants(workspace_id,kind,principal) VALUES(?,?,?)", w.ID, reader.Kind, reader.ID); err != nil {
			return err
		}
		entry.Action, entry.Subject = event.ActionRemoteGrantRead, reader
		if err := writeRemoteAudit(ctx, tx, entry); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// DeleteWorkspace 连同外键关联的授权一起删除工作空间。
func (d *Database) DeleteWorkspace(ctx context.Context, id string) error {
	return d.changeResource(ctx, event.ActionRemoteDeleteWorkspace, id, nil, "DELETE FROM remote_workspaces WHERE id=?", id)
}

// SetReadGrant 幂等修改指定主体的授权。
func (d *Database) SetReadGrant(ctx context.Context, actor remote.Principal, id string, p remote.Principal, allow bool) error {
	action := event.ActionRemoteRevokeRead
	query := "DELETE FROM remote_read_grants WHERE workspace_id=? AND kind=? AND principal=?"
	if allow {
		action = event.ActionRemoteGrantRead
		query = "INSERT INTO remote_read_grants(workspace_id,kind,principal) VALUES(?,?,?) ON CONFLICT DO NOTHING"
	}
	return d.changeResourceAs(ctx, actor, action, id, &p, query, id, p.Kind, p.ID)
}

// Workspaces 在同一数据库快照中过滤调用链的全部授权。
func (d *Database) Workspaces(ctx context.Context, chain []remote.Principal) ([]remote.Workspace, error) {
	var query strings.Builder
	query.WriteString("SELECT w.id,w.host_id,w.root FROM remote_workspaces w WHERE 1=1")
	args := appendGrantFilter(&query, chain)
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

func appendGrantFilter(query *strings.Builder, chain []remote.Principal) []any {
	args := make([]any, 0, len(chain)*2)
	for _, p := range chain {
		query.WriteString(" AND EXISTS (SELECT 1 FROM remote_read_grants g WHERE g.workspace_id=w.id AND g.kind=? AND g.principal=?)")
		args = append(args, p.Kind, p.ID)
	}
	return args
}

const readProfileSchema = `
CREATE TABLE remote_read_profiles (
 host_id TEXT PRIMARY KEY NOT NULL REFERENCES remote_hosts(id) ON DELETE CASCADE,
 username TEXT NOT NULL, host_key TEXT NOT NULL, identity TEXT NOT NULL
);
PRAGMA user_version=3;`

// SetReadProfile 原子更新单台主机的只读连接身份。
func (d *Database) SetReadProfile(ctx context.Context, id string, p remote.ReadProfile) error {
	return d.changeResource(ctx, event.ActionRemoteBindProfile, id, nil, `INSERT INTO remote_read_profiles(host_id,username,host_key,identity,credential_id)
 SELECT ?,?,?,?,NULLIF(?,'') WHERE ?='' OR EXISTS(SELECT 1 FROM remote_agent_credentials WHERE id=? AND revoked=0)
 ON CONFLICT(host_id) DO UPDATE SET username=excluded.username, host_key=excluded.host_key, identity=excluded.identity, credential_id=excluded.credential_id`, id, p.Username, p.HostKey, p.Identity, p.CredentialID, p.CredentialID, p.CredentialID)
}

// ReadTarget 在同一查询内检查授权并解析目标，隐藏不可见资源。
func (d *Database) ReadTarget(ctx context.Context, id string, chain []remote.Principal) (remote.ReadTarget, error) {
	return d.readTarget(ctx, id, chain, false)
}

// BrowserReadTarget 解析同一读取授权，允许直连目标使用已认证浏览器连接代替 SSH Agent。
func (d *Database) BrowserReadTarget(ctx context.Context, id string, user remote.Principal) (remote.ReadTarget, error) {
	return d.readTarget(ctx, id, []remote.Principal{user}, true)
}

func (d *Database) readTarget(ctx context.Context, id string, chain []remote.Principal, interactive bool) (remote.ReadTarget, error) {
	var t remote.ReadTarget
	if len(chain) == 0 {
		return t, port.ErrDenied
	}
	tx, err := d.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return t, err
	}
	defer tx.Rollback()
	var q strings.Builder
	q.WriteString(`SELECT w.id,w.host_id,w.root,h.address,COALESCE(p.username,''),COALESCE(p.host_key,''),COALESCE(c.fingerprint,p.identity,''),COALESCE(p.credential_id,''),COALESCE(m.route_id,'')
 FROM remote_workspaces w JOIN remote_hosts h ON h.id=w.host_id LEFT JOIN remote_read_profiles p ON p.host_id=h.id
 LEFT JOIN remote_agent_credentials c ON c.id=p.credential_id LEFT JOIN remote_route_members m ON m.host_id=h.id AND m.role='target'
 WHERE w.id=? AND (p.credential_id IS NULL OR c.revoked=0)`)
	args := append([]any{id}, appendGrantFilter(&q, chain)...)
	err = tx.QueryRowContext(ctx, q.String(), args...).Scan(&t.Workspace.ID, &t.Workspace.HostID, &t.Workspace.Root, &t.Address, &t.Profile.Username, &t.Profile.HostKey, &t.Profile.Identity, &t.Profile.CredentialID, &t.RouteID)
	if errors.Is(err, sql.ErrNoRows) || err == nil && t.Profile.Username == "" && (!interactive || t.RouteID != "") {
		return t, port.ErrDenied
	}
	if err != nil || t.RouteID == "" {
		return t, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT h.id,h.address,COALESCE(p.username,''),COALESCE(p.host_key,''),COALESCE(c.fingerprint,p.identity,''),COALESCE(c.revoked,0),COALESCE(p.credential_id,'')
 FROM remote_route_members m JOIN remote_hosts h ON h.id=m.host_id
 LEFT JOIN remote_read_profiles p ON p.host_id=h.id LEFT JOIN remote_agent_credentials c ON c.id=p.credential_id
 WHERE m.route_id=? AND m.role='jump' ORDER BY m.position`, t.RouteID)
	if err != nil {
		return t, err
	}
	defer rows.Close()
	for rows.Next() {
		var n remote.RouteNodeFacts
		if err := rows.Scan(&n.ID, &n.Address, &n.Username, &n.HostKey, &n.Identity, &n.Revoked, &n.CredentialID); err != nil {
			return t, err
		}
		if n.Username == "" || n.HostKey == "" || n.Identity == "" || n.Revoked {
			return t, port.ErrDenied
		}
		t.Prefix = append(t.Prefix, n)
	}
	return t, rows.Err()
}

// ManagedGrants 在同一快照中验证管理权并列出工作空间授权。
func (d *Database) ManagedGrants(ctx context.Context, actor remote.Principal) ([]remote.WorkspaceGrants, error) {
	tx, err := d.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := requireGrantManager(ctx, tx, actor); err != nil {
		return nil, err
	}
	return workspaceGrants(ctx, tx)
}

func workspaceGrants(ctx context.Context, tx *sql.Tx) ([]remote.WorkspaceGrants, error) {
	rows, err := tx.QueryContext(ctx, `SELECT w.id,w.host_id,w.root,g.kind,g.principal FROM remote_workspaces w
 LEFT JOIN remote_read_grants g ON g.workspace_id=w.id ORDER BY w.id,g.kind,g.principal`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	groups := []remote.WorkspaceGrants{}
	for rows.Next() {
		var w remote.Workspace
		var kind, id sql.NullString
		if err := rows.Scan(&w.ID, &w.HostID, &w.Root, &kind, &id); err != nil {
			return nil, err
		}
		if len(groups) == 0 || groups[len(groups)-1].Workspace.ID != w.ID {
			groups = append(groups, remote.WorkspaceGrants{Workspace: w, Readers: []remote.Principal{}})
		}
		if kind.Valid {
			last := &groups[len(groups)-1]
			last.Readers = append(last.Readers, remote.Principal{Kind: kind.String, ID: id.String})
		}
	}
	return groups, rows.Err()
}
