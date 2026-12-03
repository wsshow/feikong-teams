package sqlite

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"

	d "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
)

const jobBatchSchema = `
CREATE TABLE remote_batches(id TEXT PRIMARY KEY,owner TEXT NOT NULL,request_key TEXT NOT NULL,digest TEXT NOT NULL,stop_on_failure INTEGER NOT NULL,UNIQUE(owner,request_key));
ALTER TABLE remote_jobs ADD COLUMN batch_id TEXT REFERENCES remote_batches(id);
CREATE INDEX remote_jobs_batch ON remote_jobs(batch_id,seq);
CREATE TABLE remote_job_deps(job TEXT NOT NULL REFERENCES remote_jobs(id),requires TEXT NOT NULL REFERENCES remote_jobs(id),PRIMARY KEY(job,requires));
PRAGMA user_version=12;`

// AddBatch 原子保存整批作业和依赖，只为完全通过验证的批次分配名额。
func (s *Database) AddBatch(ctx context.Context, owner, key, digest string, b d.BatchSpec) (string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var id, old string
	err = tx.QueryRowContext(ctx, "SELECT id,digest FROM remote_batches WHERE owner=? AND request_key=?", owner, key).Scan(&id, &old)
	if err == nil {
		if digest != old {
			return "", port.ErrJobConflict
		}
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	var active int
	if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM remote_jobs WHERE owner=? AND state IN ('queued','running','cancelling')", owner).Scan(&active); err != nil {
		return "", err
	}
	if active+len(b.Steps) > 64 {
		return "", port.ErrJobCapacity
	}
	id = rand.Text()
	if _, err := tx.ExecContext(ctx, "INSERT INTO remote_batches VALUES(?,?,?,?,?)", id, owner, key, digest, b.StopOnFailure); err != nil {
		return "", err
	}
	ids := make([]string, len(b.Steps))
	for i, step := range b.Steps {
		ids[i] = rand.Text()
		raw, err := json.Marshal(step.CheckSpec)
		if err != nil {
			return "", err
		}
		_, err = tx.ExecContext(ctx, "INSERT INTO remote_jobs(id,owner,request_key,digest,spec,state,updated,batch_id) VALUES(?,?,?,?,?,'queued',unixepoch(),?)", ids[i], owner, ":"+id+":"+strconv.Itoa(i), digest, string(raw), id)
		if err != nil {
			return "", err
		}
		for _, ref := range step.After {
			if ref < 0 || ref >= i {
				return "", port.ErrJobConflict
			}
			if _, err = tx.ExecContext(ctx, "INSERT INTO remote_job_deps VALUES(?,?)", ids[i], ids[ref]); err != nil {
				return "", err
			}
		}
	}
	return id, tx.Commit()
}

// claimReadyJob 同步阻止依赖已失败的作业，再领取所有前置步骤均已成功的一项。
func (s *Database) claimReadyJob(ctx context.Context) (d.Job, error) {
	var queued bool
	if err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM remote_jobs WHERE state='queued')").Scan(&queued); err != nil || !queued {
		return d.Job{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return d.Job{}, err
	}
	defer tx.Rollback()
	// 递归传播失败，以一次更新处理多层依赖。
	_, err = tx.ExecContext(ctx, `WITH RECURSIVE blocked(id) AS (
 SELECT a.job FROM remote_job_deps a JOIN remote_jobs p ON p.id=a.requires AND p.state NOT IN ('queued','running','succeeded')
 UNION SELECT j.id FROM remote_jobs j JOIN remote_batches b ON b.id=j.batch_id AND b.stop_on_failure=1
 WHERE j.state='queued' AND EXISTS(SELECT 1 FROM remote_jobs p WHERE p.batch_id=b.id AND p.state NOT IN ('queued','running','succeeded'))
 UNION SELECT a.job FROM remote_job_deps a JOIN blocked p ON p.id=a.requires)
 UPDATE remote_jobs SET state='skipped',updated=unixepoch() WHERE state='queued' AND id IN (SELECT id FROM blocked)`)
	if err != nil {
		return d.Job{}, err
	}
	j, err := scanJob(tx.QueryRowContext(ctx, "UPDATE remote_jobs SET state='running',updated=unixepoch() WHERE seq=(SELECT j.seq FROM remote_jobs j WHERE j.state='queued' AND NOT EXISTS(SELECT 1 FROM remote_job_deps a JOIN remote_jobs p ON p.id=a.requires WHERE a.job=j.id AND p.state!='succeeded') ORDER BY j.seq LIMIT 1) RETURNING "+jobColumns))
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	if err != nil {
		return d.Job{}, err
	}
	return j, tx.Commit()
}
