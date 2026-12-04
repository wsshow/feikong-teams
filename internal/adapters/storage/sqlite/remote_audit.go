package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"fkteams/internal/domain/event"
	"fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
)

const remoteAuditSchema = `
CREATE TABLE remote_audit (
 sequence INTEGER PRIMARY KEY AUTOINCREMENT, at TEXT NOT NULL DEFAULT(strftime('%Y-%m-%dT%H:%M:%fZ','now')),
 action TEXT NOT NULL, resource TEXT NOT NULL, actors TEXT NOT NULL CHECK(json_valid(actors)),
 subject TEXT NOT NULL CHECK(json_valid(subject)), outcome TEXT NOT NULL
);
PRAGMA user_version=4;`

type auditWriter interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func writeRemoteAudit(ctx context.Context, w auditWriter, e remote.AuditEntry) error {
	actors, err := json.Marshal(e.Actors)
	if err != nil {
		return err
	}
	subject, err := json.Marshal(e.Subject)
	if err != nil {
		return err
	}
	_, err = w.ExecContext(ctx, "INSERT INTO remote_audit(action,resource,actors,subject,outcome) VALUES(?,?,?,?,?)", e.Action, e.Resource, string(actors), string(subject), e.Outcome)
	return err
}

// RecordAudit 保存单条读取审计事实。
func (d *Database) RecordAudit(ctx context.Context, e remote.AuditEntry) error {
	return writeRemoteAudit(ctx, d.db, e)
}

func (d *Database) changeResource(ctx context.Context, action, id string, subject *remote.Principal, query string, args ...any) error {
	return d.changeResourceAs(ctx, remote.LocalAdmin(), action, id, subject, query, args...)
}

func (d *Database) changeResourceAs(ctx context.Context, actor remote.Principal, action, id string, subject *remote.Principal, query string, args ...any) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if actor != remote.LocalAdmin() {
		if err := requireGrantManager(ctx, tx, actor); err != nil {
			return err
		}
	}
	result, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		if action == event.ActionRemoteRotateCredential || action == event.ActionRemoteRevokeCredential || action == event.ActionRemoteBindProfile || action == event.ActionRemoteRememberLogin || action == event.ActionRemoteSaveVault || action == event.ActionRemoteDeleteVault {
			return errors.New("credential unavailable or version changed")
		}
		if action == event.ActionRemoteUpdateHost {
			return errors.New("host address changed since editing")
		}
		if action == event.ActionRemoteDeleteRoute || action == event.ActionRemoteDeleteHost || action == event.ActionRemoteDeleteWorkspace {
			return errors.New("remote resource not found")
		}
		return tx.Commit()
	}
	if actor == remote.LocalAdmin() {
		actor = port.AdminAuditActor(ctx)
	}
	entry := remote.AuditEntry{Action: action, Resource: id, Actors: []remote.Principal{actor}, Subject: subject, Outcome: "ok"}
	if err := writeRemoteAudit(ctx, tx, entry); err != nil {
		return err
	}
	return tx.Commit()
}

// AuditBefore 按倒序游标分页读取审计，零游标表示最新一页。
func (d *Database) AuditBefore(ctx context.Context, before int64) ([]remote.AuditEntry, error) {
	return d.HostAuditBefore(ctx, "", before)
}

// HostAuditBefore 在分页前按主机标识筛选操作记录。
func (d *Database) HostAuditBefore(ctx context.Context, host string, before int64) ([]remote.AuditEntry, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT sequence,at,action,resource,actors,subject,outcome FROM remote_audit
 WHERE (?=0 OR sequence<?) AND (?='' OR resource=? OR resource GLOB ? OR (resource=? AND action IN (?,?,?,?,?,?,?,?,?)))
 ORDER BY sequence DESC LIMIT 100`, before, before, host, "host:"+host, "host:"+host+"/*", host,
		event.ActionRemoteCreateHost, event.ActionRemoteUpdateHost, event.ActionRemoteDeleteHost, event.ActionRemoteBindProfile,
		event.ActionRemoteSaveVault, event.ActionRemoteDeleteVault, event.ActionRemoteRememberLogin, event.ActionRemoteForgetLogin, event.ActionRemoteProbeRoute)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	entries := []remote.AuditEntry{}
	for rows.Next() {
		var entry remote.AuditEntry
		var actors, subject []byte
		if err := rows.Scan(&entry.Sequence, &entry.At, &entry.Action, &entry.Resource, &actors, &subject, &entry.Outcome); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(actors, &entry.Actors); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(subject, &entry.Subject); err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, rows.Err()
}

const remoteManagerSchema = `CREATE TABLE remote_grant_managers(username TEXT PRIMARY KEY NOT NULL);
PRAGMA user_version=5;`

// SetManager 在本机管理员事务内变更 Web 用户的授权管理权限。
func (d *Database) SetManager(ctx context.Context, id string, allow bool) error {
	query := "DELETE FROM remote_grant_managers WHERE username=?"
	action := event.ActionRemoteRevokeManager
	if allow {
		query = "INSERT INTO remote_grant_managers(username) VALUES(?) ON CONFLICT DO NOTHING"
		action = event.ActionRemoteGrantManager
	}
	return d.changeResource(ctx, action, id, &remote.Principal{Kind: "user", ID: id}, query, id)
}

const remoteReadKeySchema = `CREATE TABLE remote_read_keys(id TEXT PRIMARY KEY NOT NULL,kind TEXT NOT NULL CHECK(kind IN ('user','client')),
 principal TEXT NOT NULL,digest BLOB NOT NULL UNIQUE CHECK(length(digest)=32),expires INTEGER NOT NULL);
PRAGMA user_version=6;`

// CreateReadKey 保存远程只读凭据摘要和有效期。
func (d *Database) CreateReadKey(ctx context.Context, id string, p remote.Principal, digest []byte, expires int64) error {
	return d.changeResource(ctx, event.ActionRemoteIssueReadKey, id, &p, "INSERT INTO remote_read_keys(id,kind,principal,digest,expires) VALUES(?,?,?,?,?)", id, p.Kind, p.ID, digest, expires)
}

// DeleteReadKey 原子删除远程只读凭据并审计。
func (d *Database) DeleteReadKey(ctx context.Context, id string) error {
	return d.changeResource(ctx, event.ActionRemoteRevokeReadKey, id, nil, "DELETE FROM remote_read_keys WHERE id=?", id)
}

// ReadKeyPrincipal 仅解析匹配且仍然有效的凭据。
func (d *Database) ReadKeyPrincipal(ctx context.Context, digest []byte, now int64) (remote.Principal, error) {
	var p remote.Principal
	err := d.db.QueryRowContext(ctx, "SELECT kind,principal FROM remote_read_keys WHERE digest=? AND expires>?", digest, now).Scan(&p.Kind, &p.ID)
	if errors.Is(err, sql.ErrNoRows) {
		err = port.ErrDenied
	}
	return p, err
}

func requireGrantManager(ctx context.Context, tx *sql.Tx, actor remote.Principal) error {
	if actor.Kind != "user" {
		return port.ErrDenied
	}
	var enabled bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM remote_grant_managers WHERE username=?)", actor.ID).Scan(&enabled); err != nil {
		return err
	}
	if !enabled {
		return port.ErrDenied
	}
	return nil
}
