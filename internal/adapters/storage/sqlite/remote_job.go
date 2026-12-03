package sqlite

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"

	d "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
)

const remoteJobSchema = `
CREATE TABLE remote_jobs(
 seq INTEGER PRIMARY KEY, id TEXT NOT NULL UNIQUE, owner TEXT NOT NULL, request_key TEXT NOT NULL, digest TEXT NOT NULL,
 spec TEXT NOT NULL CHECK(json_valid(spec)), state TEXT NOT NULL, updated INTEGER NOT NULL,
 UNIQUE(owner,request_key));
CREATE INDEX remote_jobs_ready ON remote_jobs(state,seq);
CREATE INDEX remote_jobs_owner ON remote_jobs(owner,seq);
PRAGMA user_version=11;`
const jobColumns = "id,owner,spec,state,updated"

type jobScanner interface{ Scan(...any) error }

func scanJob(row jobScanner) (d.Job, error) {
	var j d.Job
	var data string
	err := row.Scan(&j.ID, &j.Owner, &data, &j.State, &j.Updated)
	if err == nil {
		err = json.Unmarshal([]byte(data), &j.CheckSpec)
	}
	return j, err
}

// AddJob 在一个事务中检查幂等键并保留排队名额。
func (s *Database) AddJob(ctx context.Context, owner, key, digest string, spec d.CheckSpec) (d.Job, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return d.Job{}, err
	}
	defer tx.Rollback()
	var previous string
	err = tx.QueryRowContext(ctx, "SELECT digest FROM remote_jobs WHERE owner=? AND request_key=?", owner, key).Scan(&previous)
	if err == nil {
		if previous != digest {
			return d.Job{}, port.ErrJobConflict
		}
		return scanJob(tx.QueryRowContext(ctx, "SELECT "+jobColumns+" FROM remote_jobs WHERE owner=? AND request_key=?", owner, key))
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return d.Job{}, err
	}
	var active int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM remote_jobs WHERE owner=? AND state IN ('queued','running','cancelling')", owner).Scan(&active); err != nil {
		return d.Job{}, err
	}
	if active >= 64 {
		return d.Job{}, port.ErrJobCapacity
	}
	data, err := json.Marshal(spec)
	if err != nil {
		return d.Job{}, err
	}
	j, err := scanJob(tx.QueryRowContext(ctx, "INSERT INTO remote_jobs(id,owner,request_key,digest,spec,state,updated) VALUES(?,?,?,?,?,'queued',unixepoch()) RETURNING "+jobColumns, rand.Text(), owner, key, digest, string(data)))
	if err != nil {
		return j, err
	}
	return j, tx.Commit()
}

// Jobs 返回用户最近一百个作业。
func (s *Database) Jobs(ctx context.Context, owner string) ([]d.Job, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+jobColumns+" FROM remote_jobs WHERE owner=? ORDER BY seq DESC LIMIT 100", owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []d.Job{}
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// NextJob 原子领取一个排队作业。
func (s *Database) NextJob(ctx context.Context) (d.Job, error) {
	j, err := scanJob(s.db.QueryRowContext(ctx, "UPDATE remote_jobs SET state='running',updated=unixepoch() WHERE seq=(SELECT seq FROM remote_jobs WHERE state='queued' ORDER BY seq LIMIT 1) RETURNING "+jobColumns))
	if errors.Is(err, sql.ErrNoRows) {
		return d.Job{}, nil
	}
	return j, err
}

// EndJob 持久化已领取作业的结果；已请求的取消优先。
func (s *Database) EndJob(ctx context.Context, id string, state d.JobState) error {
	_, err := s.db.ExecContext(ctx, "UPDATE remote_jobs SET state=CASE WHEN state='cancelling' THEN 'cancelled' ELSE ? END,updated=unixepoch() WHERE id=? AND state IN ('running','cancelling')", state, id)
	return err
}

// CancelJob 对排队任务立即取消，对运行中任务登记取消请求。
func (s *Database) CancelJob(ctx context.Context, owner, id string) error {
	r, err := s.db.ExecContext(ctx, "UPDATE remote_jobs SET state=CASE state WHEN 'queued' THEN 'cancelled' WHEN 'running' THEN 'cancelling' ELSE state END WHERE owner=? AND id=?", owner, id)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err == nil && n == 0 {
		return port.ErrDenied
	}
	return err
}

// InterruptJobs 将上次进程未确认结束的作业明确标记为中断。
func (s *Database) InterruptJobs(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, "UPDATE remote_jobs SET state='interrupted',updated=unixepoch() WHERE state IN ('running','cancelling')")
	return err
}
