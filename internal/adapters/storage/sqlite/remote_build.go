package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"

	d "fkteams/internal/domain/remote"
)

const remoteBuildSchema = `CREATE TABLE remote_build_jobs(
	id TEXT PRIMARY KEY, owner TEXT NOT NULL, workspace TEXT NOT NULL REFERENCES remote_workspaces(id) ON DELETE CASCADE,
	request_key TEXT NOT NULL, identity TEXT NOT NULL, profile TEXT NOT NULL, dispatch TEXT NOT NULL, created INTEGER NOT NULL,
	UNIQUE(owner,workspace,request_key));
	CREATE INDEX remote_build_owner ON remote_build_jobs(owner,workspace,identity,created);
	PRAGMA user_version=16;`

// BuildByKey 查找稳定请求键的作业及原始连接身份摘要。
func (s *Database) BuildByKey(ctx context.Context, owner, workspace, key string) (j d.BuildJob, identity string, err error) {
	err = s.db.QueryRowContext(ctx, "SELECT id,workspace,profile,dispatch,created,identity FROM remote_build_jobs WHERE owner=? AND workspace=? AND request_key=?", owner, workspace, key).Scan(&j.ID, &j.Workspace, &j.Profile, &j.Dispatch, &j.Created, &identity)
	if errors.Is(err, sql.ErrNoRows) {
		err = fs.ErrNotExist
	}
	return
}

// ReserveBuild 在派发前保存意图，应用中断后同一请求不会再次启动服务实例。
func (s *Database) ReserveBuild(ctx context.Context, owner, key, identity string, j d.BuildJob) error {
	_, err := s.db.ExecContext(ctx, "INSERT INTO remote_build_jobs(id,owner,workspace,request_key,identity,profile,dispatch,created) VALUES(?,?,?,?,?,?,?,?)", j.ID, owner, j.Workspace, key, identity, j.Profile, j.Dispatch, j.Created)
	return err
}

// BuildByID 逐次核对作业所有者、工作空间和远端身份。
func (s *Database) BuildByID(ctx context.Context, owner, workspace, identity, id string) (d.BuildJob, error) {
	var j d.BuildJob
	err := s.db.QueryRowContext(ctx, "SELECT id,workspace,profile,dispatch,created FROM remote_build_jobs WHERE owner=? AND workspace=? AND identity=? AND id=?", owner, workspace, identity, id).Scan(&j.ID, &j.Workspace, &j.Profile, &j.Dispatch, &j.Created)
	return j, err
}

// BuildList 列出同一主体和连接身份下最近一百项构建。
func (s *Database) BuildList(ctx context.Context, owner, workspace, identity string) ([]d.BuildJob, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id,workspace,profile,dispatch,created FROM remote_build_jobs WHERE owner=? AND workspace=? AND identity=? ORDER BY created DESC,rowid DESC LIMIT 100", owner, workspace, identity)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []d.BuildJob{}
	for rows.Next() {
		var j d.BuildJob
		if err := rows.Scan(&j.ID, &j.Workspace, &j.Profile, &j.Dispatch, &j.Created); err != nil {
			return nil, err
		}
		result = append(result, j)
	}
	return result, rows.Err()
}

// SetBuildDispatch 保存命令受理结果，独立于构建进程的最终退出状态。
func (s *Database) SetBuildDispatch(ctx context.Context, id, state string) error {
	result, err := s.db.ExecContext(ctx, "UPDATE remote_build_jobs SET dispatch=? WHERE id=?", state, id)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n != 1 {
		return fs.ErrNotExist
	}
	return err
}
