package sqlite

import (
	"context"

	d "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
)

const jobEventSchema = `
CREATE TABLE remote_job_events(
 seq INTEGER PRIMARY KEY,job_id TEXT NOT NULL UNIQUE REFERENCES remote_jobs(id),owner TEXT NOT NULL,
 state TEXT NOT NULL,created INTEGER NOT NULL,acknowledged INTEGER);
CREATE INDEX remote_job_event_inbox ON remote_job_events(owner,seq) WHERE acknowledged IS NULL;
INSERT INTO remote_job_events(job_id,owner,state,created) SELECT id,owner,state,updated FROM remote_jobs
 WHERE state NOT IN ('queued','running','cancelling') ORDER BY seq;
CREATE TRIGGER remote_job_finished AFTER UPDATE OF state ON remote_jobs
 WHEN OLD.state!=NEW.state AND NEW.state NOT IN ('queued','running','cancelling')
 BEGIN INSERT INTO remote_job_events(job_id,owner,state,created) VALUES(NEW.id,NEW.owner,NEW.state,unixepoch()); END;
PRAGMA user_version=13;`

// JobEvents 读取当前用户最早一页尚未确认的完成事件。
func (s *Database) JobEvents(ctx context.Context, owner string) ([]d.JobEvent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT e.seq,e.job_id,e.state,e.created,json_extract(j.spec,'$.workspace'),json_extract(j.spec,'$.path')
 FROM remote_job_events e JOIN remote_jobs j ON j.id=e.job_id WHERE e.owner=? AND e.acknowledged IS NULL ORDER BY e.seq LIMIT 50`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []d.JobEvent{}
	for rows.Next() {
		var e d.JobEvent
		if err := rows.Scan(&e.Sequence, &e.Job, &e.State, &e.Created, &e.Workspace, &e.Path); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// AckJobEvent 按归属和稳定作业标识确认一次完成投递，重试保持幂等。
func (s *Database) AckJobEvent(ctx context.Context, owner, id string) error {
	r, err := s.db.ExecContext(ctx, "UPDATE remote_job_events SET acknowledged=COALESCE(acknowledged,unixepoch()) WHERE owner=? AND job_id=?", owner, id)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err == nil && n == 0 {
		return port.ErrDenied
	}
	return err
}
