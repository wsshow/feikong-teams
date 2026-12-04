package remote

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fkteams/internal/app/config"
	"fkteams/internal/runtime/approval"
	"io/fs"
	"slices"
	"time"

	"fkteams/internal/app/workspace"
	"fkteams/internal/domain/event"
	d "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
)

// BuildRequest 标识工作空间和构建实例。Profile 与 Key 仅用于首次派发及幂等重试。
type BuildRequest struct {
	WorkspaceID string `json:"workspace_id" jsonschema:"required"`
	Profile     string `json:"profile,omitempty" jsonschema:"description=服务器上已部署的构建模板名"`
	Key         string `json:"request_key,omitempty" jsonschema:"description=同一提交和重试使用相同标识"`
	ID          string `json:"job_id,omitempty"`
	After       string `json:"after,omitempty" jsonschema:"description=上次日志末尾的 -- cursor 值"`
}

// BuildResult 将派发回执、实时状态和远端日志分别交给调用方。
type BuildResult struct {
	Job  *d.BuildJob  `json:"job,omitempty"`
	Jobs []d.BuildJob `json:"jobs,omitempty"`
	*d.CommandResult
}

// AgentBuild 将构建委托给受管主机的服务管理器，应用仅登记作业与派发结果。
func AgentBuild(ctx context.Context, agent, action string, req BuildRequest, confirm func(context.Context, d.Host, d.ManagedCommand) bool) (*BuildResult, error) {
	c, chain, err := DirectAccess(ctx, agent)
	if err != nil {
		return nil, port.ErrDenied
	}
	a := ctx.Value(callerKey{}).(callerAccess)
	if !a.editOwner || a.jobs == nil || a.jobs.catalog != c {
		return nil, port.ErrDenied
	}
	s := a.jobs
	return withWorkspaceAccess(c, ctx, chain, req.WorkspaceID, action, true, true, nil, func(ctx context.Context, t d.ReadTarget, reader port.FileReader) (*BuildResult, error) {
		files, ok := reader.(port.BrowserFiles)
		if !ok {
			return nil, ErrConnectFirst
		}
		raw, err := json.Marshal(files.UploadTarget(t, ""))
		if err != nil {
			return nil, err
		}
		identity := workspace.TextVersion(raw)
		owner := chain[0].ID
		result := &BuildResult{}
		if action == event.ActionRemoteBuildList {
			result.Jobs, err = s.store.BuildList(ctx, owner, t.Workspace.ID, identity)
			return result, err
		}
		if action == event.ActionRemoteBuildProfiles {
			command, _ := d.BuildCommand(action, "", "", "")
			result.CommandResult, err = files.RunCommand(ctx, t, command)
			return result, err
		}
		// 同一工作空间的派发与取消按序处理；只读日志独立读取。
		write := action == event.ActionRemoteBuildStart || action == event.ActionRemoteBuildCancel
		if write {
			release, err := s.buildLocks.Acquire(ctx, t.Workspace.ID)
			if err != nil {
				return nil, err
			}
			defer release()
		}
		var job d.BuildJob
		if action == event.ActionRemoteBuildStart {
			if !resourceID.MatchString(req.Key) {
				return nil, ErrInvalidPath
			}
			old, pin, err := s.store.BuildByKey(ctx, owner, t.Workspace.ID, req.Key)
			if err == nil {
				if pin != identity || old.Profile != req.Profile {
					return nil, port.ErrJobConflict
				}
				result.Job = &old
				return result, nil
			}
			if !errors.Is(err, fs.ErrNotExist) {
				return nil, err
			}
			job = d.BuildJob{ID: rand.Text(), Workspace: t.Workspace.ID, Profile: req.Profile, Dispatch: "unconfirmed", Created: time.Now().Unix()}
		} else {
			job, err = s.store.BuildByID(ctx, owner, t.Workspace.ID, identity, req.ID)
			if err != nil {
				return nil, port.ErrDenied
			}
		}
		command, ok := d.BuildCommand(action, job.Profile, job.ID, req.After)
		if !ok {
			return nil, errors.New("invalid build operation")
		}
		result.Job = &job
		if write {
			host := d.Host{ID: t.Workspace.HostID, Address: t.Address}
			unit := d.BuildUnit(job.Profile, job.ID)
			canonical, err := resolveService(ctx, t, reader, unit)
			if err != nil {
				return nil, err
			}
			if canonical.unit != unit {
				return nil, port.ErrDenied
			}
			operation := "start"
			if action == event.ActionRemoteBuildCancel {
				operation = "stop"
			}
			decision := serviceDecision(host.ID, unit, canonical.unit, operation)
			// 构建另外沿用通用命令审批偏好，自动批准不能放宽服务规则。
			auto := config.Get().Tools.Approval.AutoApprove
			if decision == d.ServiceDirect && !slices.Contains(auto, approval.StoreCommand) && !slices.Contains(auto, "all") {
				decision = d.ServiceConfirm
			}
			if err := authorizeService(ctx, decision, host, command, confirm); err != nil {
				return nil, err
			}
			if decision == d.ServiceConfirm {
				verified, err := resolveService(ctx, t, reader, unit)
				if err != nil {
					return nil, err
				}
				if verified.unit != unit {
					return nil, port.ErrDenied
				}
			}
			if current := serviceDecision(host.ID, unit, unit, operation); current == d.ServiceManual || current == d.ServiceConfirm && decision != d.ServiceConfirm {
				return nil, port.ErrDenied
			}
			if _, _, err := DirectAccess(ctx, agent); err != nil {
				return nil, err
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if action == event.ActionRemoteBuildStart {
				if err := s.store.ReserveBuild(ctx, owner, req.Key, identity, job); err != nil {
					return nil, err
				}
			}
			if err := c.store.RecordAudit(ctx, d.AuditEntry{Action: action, Resource: t.Workspace.ID + "/" + job.ID, Actors: chain, Outcome: "dispatching"}); err != nil {
				return nil, err
			}
		}
		result.CommandResult, err = files.RunCommand(ctx, t, command)
		if err != nil {
			return nil, err
		}
		if write {
			if result.ExitCode == 0 {
				job.Dispatch = "accepted"
				if action == event.ActionRemoteBuildCancel {
					job.Dispatch = "stop_requested"
				}
			} else if action == event.ActionRemoteBuildStart {
				job.Dispatch = "rejected"
			}
			if err := s.store.SetBuildDispatch(ctx, job.ID, job.Dispatch); err != nil {
				return nil, err
			}
		}
		return result, nil
	})
}
