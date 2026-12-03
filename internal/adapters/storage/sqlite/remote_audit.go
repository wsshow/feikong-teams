package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"fkteams/internal/domain/event"
	"fkteams/internal/domain/remote"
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
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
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
	entry := remote.AuditEntry{Action: action, Resource: id, Actors: []remote.Principal{{Kind: "system", ID: "local-admin"}}, Subject: subject, Outcome: "ok"}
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
