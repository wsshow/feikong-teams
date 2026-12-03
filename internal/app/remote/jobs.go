package remote

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"fkteams/internal/app/workspace"
	d "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
	"fkteams/internal/runtime/log"
	"fkteams/internal/runtime/resources"
)

// Jobs 执行用户显式提交的有界工作空间核验，作业的事实来源是持久存储。
type Jobs struct {
	buildLocks resources.KeyedLocks
	catalog    *Catalog
	store      port.JobStore
	mu         sync.Mutex
	active     map[string]context.CancelFunc
	stop       context.CancelFunc
	stopErr    error
	done       chan struct{}
	wake       chan struct{}
}

// NewJobs 绑定实例级运行队列。
func NewJobs(c *Catalog, store port.JobStore) *Jobs {
	return &Jobs{catalog: c, store: store, active: map[string]context.CancelFunc{}, wake: make(chan struct{}, 3)}
}

// Name 返回生命周期服务名。
func (*Jobs) Name() string { return "workspace-jobs" }

// Start 先标识上次中断，再开始领取持久作业。
func (s *Jobs) Start(parent context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stop != nil {
		return nil
	}
	if err := s.store.InterruptJobs(parent); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(parent)
	s.stop = cancel
	s.done = make(chan struct{})
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() { defer wg.Done(); s.worker(ctx) }()
	}
	go func(done chan struct{}) { wg.Wait(); close(done) }(s.done)
	return nil
}

// Stop 取消并等待所有作业收尾。
func (s *Jobs) Stop(ctx context.Context) error {
	s.mu.Lock()
	if s.stop == nil {
		s.mu.Unlock()
		return nil
	}
	s.stop()
	done := s.done
	s.mu.Unlock()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-done:
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.stopErr
	}
}

func (s *Jobs) worker(ctx context.Context) {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		s.mu.Lock()
		j, err := s.store.NextJob(ctx)
		var run context.Context
		var cancel context.CancelFunc
		if err == nil && j.ID != "" {
			run, cancel = context.WithTimeout(ctx, time.Duration(j.Timeout)*time.Second)
			s.active[j.ID] = cancel
		}
		s.mu.Unlock()
		if j.ID != "" && err == nil {
			chain := []d.Principal{{Kind: "user", ID: j.Owner}}
			data, readErr := s.catalog.readFile(run, chain, j.Workspace, j.Path, false, func(context.Context, string) bool { return true })
			state := d.Succeeded
			switch {
			case ctx.Err() != nil:
				state = d.Interrupted
			case errors.Is(run.Err(), context.DeadlineExceeded):
				state = d.TimedOut
			case errors.Is(run.Err(), context.Canceled):
				state = d.Cancelled
			case errors.Is(readErr, port.ErrDenied):
				state = d.Denied
			case readErr != nil:
				state = d.Unconfirmed
			case workspace.TextVersion(data) != j.Version:
				state = d.Changed
			}
			cancel()
			// 结果保存失败时只重试记录结果，绝不重复执行。
			for {
				saveCtx, done := context.WithTimeout(context.Background(), 3*time.Second)
				err = s.store.EndJob(saveCtx, j.ID, state)
				done()
				if err == nil || ctx.Err() != nil {
					break
				}
				log.Printf("persist workspace job result: %v", err)
				select {
				case <-ctx.Done():
				case <-tick.C:
				}
			}
			s.mu.Lock()
			s.stopErr = errors.Join(s.stopErr, err)
			delete(s.active, j.ID)
			s.mu.Unlock()
			continue
		}
		if err != nil && ctx.Err() == nil {
			log.Printf("claim workspace job: %v", err)
		}
		select {
		case <-ctx.Done():
		case <-s.wake:
		case <-tick.C:
		}
	}
}
func (s *Jobs) validate(ctx context.Context, user d.Principal, spec d.CheckSpec) error {
	if user.Kind != "user" || !validPrincipal(user) {
		return port.ErrDenied
	}
	hash, err := hex.DecodeString(spec.Version)
	if !resourceID.MatchString(spec.Workspace) || !validFileName(spec.Path) || err != nil || len(hash) != 32 || hex.EncodeToString(hash) != spec.Version || spec.Timeout < 1 || spec.Timeout > 30 {
		return ErrInvalidText
	}
	_, err = s.catalog.store.ReadTarget(ctx, spec.Workspace, []d.Principal{user})
	return err
}

// Submit 只受理已授权的文件版本核验，用同一请求键安全重试。
func (s *Jobs) Submit(ctx context.Context, user d.Principal, key string, spec d.CheckSpec) (d.Job, error) {
	if !resourceID.MatchString(key) {
		return d.Job{}, ErrInvalidText
	}
	if err := s.validate(ctx, user, spec); err != nil {
		return d.Job{}, err
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		return d.Job{}, err
	}
	j, err := s.store.AddJob(ctx, user.ID, key, workspace.TextVersion(raw), spec)
	if err == nil {
		select {
		case s.wake <- struct{}{}:
		default:
		}
	}
	return j, err
}

// List 仅返回当前用户的持久作业。
func (s *Jobs) List(ctx context.Context, user d.Principal) ([]d.Job, error) {
	if user.Kind != "user" || !validPrincipal(user) {
		return nil, port.ErrDenied
	}
	return s.store.Jobs(ctx, user.ID)
}

// Cancel 在请求者的归属范围内中止排队或正在运行的核验。
func (s *Jobs) Cancel(ctx context.Context, user d.Principal, id string) error {
	if user.Kind != "user" || !validPrincipal(user) {
		return port.ErrDenied
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.store.CancelJob(ctx, user.ID, id); err != nil {
		return err
	}
	if cancel := s.active[id]; cancel != nil {
		cancel()
	}
	return nil
}

// SubmitBatch 校验每步的权限和前置关系，然后一次性持久化。
func (s *Jobs) SubmitBatch(ctx context.Context, p d.Principal, key string, b d.BatchSpec) (string, error) {
	if !resourceID.MatchString(key) || len(b.Steps) == 0 || len(b.Steps) > 32 {
		return "", ErrInvalidText
	}
	for i, step := range b.Steps {
		if err := s.validate(ctx, p, step.CheckSpec); err != nil {
			return "", err
		}
		seen := map[int]bool{}
		for _, j := range step.After {
			if j < 0 || j >= i || seen[j] {
				return "", ErrInvalidText
			}
			seen[j] = true
		}
	}
	raw, err := json.Marshal(b)
	if err != nil {
		return "", err
	}
	id, err := s.store.AddBatch(ctx, p.ID, key, workspace.TextVersion(raw), b)
	if err == nil {
		for range min(3, len(b.Steps)) {
			select {
			case s.wake <- struct{}{}:
			default:
			}
		}
	}
	return id, err
}

// Inbox 返回当前交互用户未确认的完成通知。
func (s *Jobs) Inbox(ctx context.Context, p d.Principal) ([]d.JobEvent, error) {
	if p.Kind != "user" || !validPrincipal(p) {
		return nil, port.ErrDenied
	}
	return s.store.JobEvents(ctx, p.ID)
}

// Acknowledge 记录交互用户对单个事件的收件确认。
func (s *Jobs) Acknowledge(ctx context.Context, p d.Principal, id string) error {
	if p.Kind != "user" || !validPrincipal(p) || !resourceID.MatchString(id) {
		return port.ErrDenied
	}
	return s.store.AckJobEvent(ctx, p.ID, id)
}

// SetJobPolicy 以已查看版本修改队列配额，已派发任务继续收尾。
func (s *Jobs) SetJobPolicy(ctx context.Context, p d.JobPolicy) error {
	if p.Parallel < 1 || p.Parallel > 8 || p.Quota < 1 || p.Quota > 512 || p.Revision < 1 {
		return ErrInvalidText
	}
	return s.store.SetJobPolicy(ctx, p)
}

// History 获取当前用户选定作业的状态变化。
func (s *Jobs) History(ctx context.Context, p d.Principal, id string, after int64) ([]d.JobTransition, error) {
	if p.Kind != "user" || !validPrincipal(p) || !resourceID.MatchString(id) {
		return nil, port.ErrDenied
	}
	if after < 0 {
		return nil, ErrInvalidText
	}
	return s.store.JobHistory(ctx, p.ID, id, after)
}
