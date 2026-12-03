package remote

import (
	"context"

	"fkteams/internal/domain/event"
	d "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
)

// AgentJobRequest 标识被选中的工作空间及核验作业。
type AgentJobRequest struct {
	WorkspaceID string       `json:"workspace_id" jsonschema:"required"`
	Check       *d.CheckSpec `json:"-"`
	Key         string       `json:"-"`
	JobID       string       `json:"job_id,omitempty"`
	After       int64        `json:"after,omitempty"`
}

// AgentJobResult 返回持久作业或按游标查询的状态变化。
type AgentJobResult struct {
	Jobs    []d.Job           `json:"jobs,omitempty"`
	Job     *d.Job            `json:"job,omitempty"`
	History []d.JobTransition `json:"history,omitempty"`
}

// AgentJob 在已认证回合中查询或取消目标用户和工作空间的核验作业。
func AgentJob(ctx context.Context, agent, action string, req AgentJobRequest) (*AgentJobResult, error) {
	c, chain, err := DirectAccess(ctx, agent)
	if err != nil || !resourceID.MatchString(req.WorkspaceID) {
		return nil, port.ErrDenied
	}
	a := ctx.Value(callerKey{}).(callerAccess)
	s := a.jobs
	if s == nil || s.catalog != c {
		return nil, port.ErrDenied
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, _, err := c.fileTarget(ctx, req.WorkspaceID, chain, true); err != nil {
		return nil, err
	}
	if !a.valid() {
		return nil, port.ErrDenied
	}
	user := chain[0]
	result := &AgentJobResult{}
	if action == event.ActionRemoteTaskSubmit {
		if req.Check == nil || req.Check.Workspace != req.WorkspaceID {
			return nil, ErrInvalidText
		}
		job, err := s.Submit(ctx, user, req.Key, *req.Check)
		result.Job = &job
		return result, err
	}
	if action == event.ActionRemoteTaskList {
		result.Jobs, err = s.store.WorkspaceJobs(ctx, user.ID, req.WorkspaceID)
		return result, err
	}
	if !resourceID.MatchString(req.JobID) {
		return nil, ErrInvalidText
	}
	job, err := s.store.WorkspaceJob(ctx, user.ID, req.WorkspaceID, req.JobID)
	if err != nil {
		return nil, err
	}
	result.Job = &job
	switch action {
	case event.ActionRemoteTaskGet:
	case event.ActionRemoteTaskOutput:
		result.History, err = s.History(ctx, user, job.ID, req.After)
	case event.ActionRemoteTaskCancel:
		if err = c.store.RecordAudit(ctx, d.AuditEntry{Action: action, Resource: req.WorkspaceID, Actors: chain, Outcome: "requested"}); err == nil {
			err = s.Cancel(ctx, user, job.ID)
		}
		if err == nil {
			job, err = s.store.WorkspaceJob(ctx, user.ID, req.WorkspaceID, req.JobID)
		}
	default:
		return nil, ErrInvalidText
	}
	return result, err
}
