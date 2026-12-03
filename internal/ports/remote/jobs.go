package remote

import (
	"context"
	"errors"
	"fkteams/internal/domain/remote"
)

// JobStore 保存按用户隔离的核验作业和恢复所需状态。
type JobStore interface {
	BuildByKey(context.Context, string, string, string) (remote.BuildJob, string, error)
	ReserveBuild(context.Context, string, string, string, remote.BuildJob) error
	BuildByID(context.Context, string, string, string, string) (remote.BuildJob, error)
	BuildList(context.Context, string, string, string) ([]remote.BuildJob, error)
	SetBuildDispatch(context.Context, string, string) error
	WorkspaceJobs(context.Context, string, string) ([]remote.Job, error)
	WorkspaceJob(context.Context, string, string, string) (remote.Job, error)
	SetJobPolicy(context.Context, remote.JobPolicy) error
	JobHistory(context.Context, string, string, int64) ([]remote.JobTransition, error)
	JobEvents(context.Context, string) ([]remote.JobEvent, error)
	AckJobEvent(context.Context, string, string) error
	AddBatch(context.Context, string, string, string, remote.BatchSpec) (string, error)
	AddJob(context.Context, string, string, string, remote.CheckSpec) (remote.Job, error)
	Jobs(context.Context, string) ([]remote.Job, error)
	NextJob(context.Context) (remote.Job, error)
	EndJob(context.Context, string, remote.JobState) error
	CancelJob(context.Context, string, string) error
	InterruptJobs(context.Context) error
}

// ErrJobConflict 表示同一提交键已绑定其他请求。
var ErrJobConflict = errors.New("job request key conflict")

// ErrJobCapacity 表示当前用户待处理作业已达配额。
var ErrJobCapacity = errors.New("job quota exceeded")
