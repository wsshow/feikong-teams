package sqlite

import (
	"context"
	d "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
)

const jobHistorySchema = `
CREATE TABLE remote_job_history(seq INTEGER PRIMARY KEY,job TEXT NOT NULL REFERENCES remote_jobs(id),at INTEGER NOT NULL,state TEXT NOT NULL,snapshot INTEGER NOT NULL DEFAULT 0);
CREATE INDEX remote_job_history_cursor ON remote_job_history(job,seq);
INSERT INTO remote_job_history(job,at,state,snapshot) SELECT id,updated,state,1 FROM remote_jobs ORDER BY seq;
CREATE TRIGGER job_created AFTER INSERT ON remote_jobs BEGIN INSERT INTO remote_job_history(job,at,state) VALUES(NEW.id,NEW.updated,NEW.state); END;
CREATE TRIGGER job_transition AFTER UPDATE OF state ON remote_jobs WHEN OLD.state!=NEW.state
 BEGIN INSERT INTO remote_job_history(job,at,state) VALUES(NEW.id,unixepoch(),NEW.state); END;
PRAGMA user_version=15;`

// JobHistory 返回已核对所有者的作业状态记录，支持排他游标。
func (s *Database) JobHistory(ctx context.Context, owner, id string, after int64) ([]d.JobTransition, error) {
	var visible bool
	if err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM remote_jobs WHERE owner=? AND id=?)", owner, id).Scan(&visible); err != nil {
		return nil, err
	}
	if !visible {
		return nil, port.ErrDenied
	}
	rows, err := s.db.QueryContext(ctx, "SELECT seq,at,state,snapshot FROM remote_job_history WHERE job=? AND seq>? ORDER BY seq LIMIT 100", id, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []d.JobTransition{}
	for rows.Next() {
		var r d.JobTransition
		if err := rows.Scan(&r.Sequence, &r.At, &r.State, &r.Snapshot); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
