package sqlite

import (
	"context"
	"database/sql"
	"fkteams/internal/domain/event"
	d "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
)

const jobPolicySchema = `
CREATE TABLE remote_job_policy(id INTEGER PRIMARY KEY CHECK(id=1),parallel INTEGER NOT NULL CHECK(parallel BETWEEN 1 AND 8),
 quota INTEGER NOT NULL CHECK(quota BETWEEN 1 AND 512),revision INTEGER NOT NULL CHECK(revision>0));
INSERT INTO remote_job_policy VALUES(1,3,64,1);
PRAGMA user_version=14;`

// SetJobPolicy 按已查看的版本提交作业限制，并记录管理员审计。
func (s *Database) SetJobPolicy(ctx context.Context, p d.JobPolicy) error {
	return s.changeResource(ctx, event.ActionRemoteJobPolicy, "jobs", nil, "UPDATE remote_job_policy SET parallel=?,quota=?,revision=revision+1 WHERE id=1 AND revision=?", p.Parallel, p.Quota, p.Revision)
}

func reserveJobQuota(ctx context.Context, tx *sql.Tx, owner string, count int) error {
	var available int
	if err := tx.QueryRowContext(ctx, "SELECT quota-(SELECT count(*) FROM remote_jobs WHERE owner=? AND state IN ('queued','running','cancelling')) FROM remote_job_policy WHERE id=1", owner).Scan(&available); err != nil {
		return err
	}
	if count > available {
		return port.ErrJobCapacity
	}
	return nil
}
