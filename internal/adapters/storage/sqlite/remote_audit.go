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
		if action == event.ActionRemoteDeleteHost || action == event.ActionRemoteDeleteWorkspace {
			return errors.New("remote resource not found")
		}
		return tx.Commit()
	}
	entry := remote.AuditEntry{Action: action, Resource: id, Actors: []remote.Principal{actor}, Subject: subject, Outcome: "ok"}
	if err := writeRemoteAudit(ctx, tx, entry); err != nil {
		return err
	}
	return tx.Commit()
}

// AuditBefore 按倒序游标分页读取审计，零游标表示最新一页。
func (d *Database) AuditBefore(ctx context.Context, before int64) ([]remote.AuditEntry, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT sequence,at,action,resource,actors,subject,outcome FROM remote_audit
 WHERE (?=0 OR sequence<?) ORDER BY sequence DESC LIMIT 100`, before, before)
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
