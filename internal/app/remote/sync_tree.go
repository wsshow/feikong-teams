package remote

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path"
	"strings"

	"fkteams/internal/app/workspace"
	"fkteams/internal/domain/event"
	d "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
)

// TreeSyncRequest 选择源目录、目标目录及本次预览版本。
type TreeSyncRequest struct {
	SourceWorkspace string `json:"source_workspace" jsonschema:"required"`
	SourcePath      string `json:"source_path,omitempty"`
	TargetWorkspace string `json:"target_workspace" jsonschema:"required"`
	TargetPath      string `json:"target_path,omitempty"`
	ApplyVersion    string `json:"apply_version,omitempty" jsonschema:"description=留空预览，提交时传入预览版本"`
}

// TreeSyncEntry 描述一次单向同步中的相对路径和预期内容版本。
type TreeSyncEntry struct {
	Path          string `json:"path"`
	Action        string `json:"action"`
	SourceVersion string `json:"source_version,omitempty"`
	TargetVersion string `json:"target_version,omitempty"`
}

// TreeSyncResult 报告计划与已经确认的写入。中途失败时可重新预览剩余差异。
type TreeSyncResult struct {
	Version   string          `json:"version"`
	Entries   []TreeSyncEntry `json:"entries"`
	Completed int             `json:"completed"`
	Failed    *string         `json:"failed_path,omitempty"`
}

type syncLocation struct {
	files  port.BrowserFiles
	target d.ReadTarget
	base   string
}

func (s syncLocation) stat(ctx context.Context, rel string) (*d.DirectoryEntry, error) {
	return s.files.Stat(ctx, s.target, path.Join(s.base, rel))
}

func (s syncLocation) read(ctx context.Context, rel string) ([]byte, error) {
	return s.files.ReadFile(ctx, s.target, path.Join(s.base, rel))
}

// AgentSyncTree 在源和目标的授权同时有效期间预览或应用有界的单向目录同步。
func (c *Catalog) AgentSyncTree(ctx context.Context, agent string, req TreeSyncRequest, confirm func(context.Context, []TreeSyncEntry) bool) (*TreeSyncResult, error) {
	owner, chain, err := DirectAccess(ctx, agent)
	if err != nil || owner != c {
		return nil, port.ErrDenied
	}
	apply := req.ApplyVersion != ""
	if apply && (!ctx.Value(callerKey{}).(callerAccess).editOwner || confirm == nil) {
		return nil, port.ErrDenied
	}
	action := event.ActionRemoteSyncTree
	if apply {
		action = event.ActionRemoteSyncApply
	}
	read := func(ctx context.Context, id, base, act string, fn func(context.Context, syncLocation) (*TreeSyncResult, error)) (*TreeSyncResult, error) {
		return withWorkspaceAccess(c, ctx, chain, id, act, base == "" || validFileName(base), true, nil, func(ctx context.Context, t d.ReadTarget, r port.FileReader) (*TreeSyncResult, error) {
			files, ok := r.(port.BrowserFiles)
			if !ok {
				return nil, ErrConnectFirst
			}
			return fn(ctx, syncLocation{files, t, base})
		})
	}
	return read(ctx, req.SourceWorkspace, req.SourcePath, event.ActionRemoteSyncTree, func(ctx context.Context, src syncLocation) (*TreeSyncResult, error) {
		return read(ctx, req.TargetWorkspace, req.TargetPath, action, func(ctx context.Context, dst syncLocation) (*TreeSyncResult, error) {
			plan, err := planTree(ctx, src, dst)
			if err != nil || !apply {
				return plan, err
			}
			if plan.Version != req.ApplyVersion {
				return nil, workspace.ErrVersionConflict
			}
			canEdit, err := c.store.CanEdit(ctx, req.TargetWorkspace, chain[0].ID)
			if err != nil {
				return nil, err
			}
			if !canEdit {
				return nil, ErrTextReadOnly
			}
			if !confirm(ctx, plan.Entries) {
				return nil, port.ErrDenied
			}
			release, err := c.edits.Acquire(ctx, "publish")
			if err != nil {
				return nil, err
			}
			defer release()
			authorize := func(write func() error) error {
				return c.publishWorkspaceChange(ctx, agent, dst.target, dst.files, event.ActionRemoteSyncApply, write)
			}
			for _, entry := range plan.Entries {
				if entry.Action == "unchanged" {
					continue
				}
				if err := applyTreeEntry(ctx, src, dst, entry, authorize); err != nil {
					plan.Failed = &entry.Path
					break
				}
				plan.Completed++
			}
			return plan, nil
		})
	})
}

func applyTreeEntry(ctx context.Context, src, dst syncLocation, entry TreeSyncEntry, authorize func(func() error) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	name := path.Join(dst.base, entry.Path)
	if entry.Action == "mkdir" {
		info, err := src.stat(ctx, entry.Path)
		if err != nil {
			return err
		}
		if !info.Directory {
			return workspace.ErrVersionConflict
		}
		return dst.files.CreateDirectory(ctx, dst.target, name, authorize)
	}
	data, err := src.read(ctx, entry.Path)
	if err != nil {
		return err
	}
	if workspace.TextVersion(data) != entry.SourceVersion {
		return workspace.ErrVersionConflict
	}
	if entry.Action == "create" {
		return dst.files.CreateFile(ctx, dst.target, name, data, authorize)
	}
	return dst.files.ReplaceFile(ctx, dst.target, name, entry.TargetVersion, data, authorize)
}

func planTree(ctx context.Context, src, dst syncLocation) (*TreeSyncResult, error) {
	source := src.files.UploadTarget(src.target, src.base)
	target := dst.files.UploadTarget(dst.target, dst.base)
	left := strings.TrimSuffix(path.Join(source.Workspace.Root, source.Path), "/") + "/"
	right := strings.TrimSuffix(path.Join(target.Workspace.Root, target.Path), "/") + "/"
	if source.Fingerprint == target.Fingerprint && (strings.HasPrefix(left, right) || strings.HasPrefix(right, left)) {
		return nil, errors.New("overlapping sync directories")
	}
	info, err := src.stat(ctx, "")
	if err != nil {
		return nil, err
	}
	if !info.Directory {
		return nil, errors.New("expected source directory")
	}
	if dst.base != "" {
		parent := path.Dir(dst.base)
		if parent == "." {
			parent = ""
		}
		info, err := dst.files.Stat(ctx, dst.target, parent)
		if err != nil {
			return nil, err
		}
		if !info.Directory {
			return nil, ErrInvalidPath
		}
	}
	plan := &TreeSyncResult{}
	pending := []string{""}
	var total int64
	for i := 0; i < len(pending); i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rel := pending[i]
		sourceInfo, err := src.stat(ctx, rel)
		if err != nil {
			return nil, err
		}
		dest, err := dst.stat(ctx, rel)
		missing := errors.Is(err, fs.ErrNotExist)
		if err != nil && !missing {
			return nil, err
		}
		if !missing && dest.Directory != sourceInfo.Directory {
			return nil, errors.New("conflicting sync path types")
		}
		item := TreeSyncEntry{Path: rel, Action: "unchanged"}
		if sourceInfo.Directory {
			if missing {
				if path.Join(dst.base, rel) == "" {
					return nil, ErrInvalidPath
				}
				item.Action = "mkdir"
			}
			page, err := src.files.ListDirectory(ctx, src.target, path.Join(src.base, rel), "")
			if err != nil {
				return nil, err
			}
			if page.Next != "" {
				return nil, errors.New("sync entry limit exceeded")
			}
			for _, child := range page.Entries {
				if !validFileName(child.Name) || path.Base(child.Name) != child.Name {
					return nil, ErrInvalidPath
				}
				if strings.HasPrefix(child.Name, ".fkteams-") {
					continue
				}
				pending = append(pending, path.Join(rel, child.Name))
			}
			if len(pending) > 128 {
				return nil, errors.New("sync entry limit exceeded")
			}
		} else {
			if sourceInfo.Size < 0 || sourceInfo.Size > 1<<20 {
				return nil, port.ErrFileTooLarge
			}
			data, err := src.read(ctx, rel)
			if err != nil {
				return nil, err
			}
			total += int64(len(data))
			if total > 16<<20 {
				return nil, port.ErrFileTooLarge
			}
			item.SourceVersion = workspace.TextVersion(data)
			item.Action = "create"
			if !missing {
				old, err := dst.read(ctx, rel)
				if err != nil {
					return nil, err
				}
				item.TargetVersion = workspace.TextVersion(old)
				item.Action = "update"
				if item.SourceVersion == item.TargetVersion {
					item.Action = "unchanged"
				}
			}
		}
		plan.Entries = append(plan.Entries, item)
	}
	raw, err := json.Marshal(struct {
		Source, Target d.UploadTarget
		Entries        []TreeSyncEntry
	}{source, target, plan.Entries})
	if err != nil {
		return nil, err
	}
	plan.Version = workspace.TextVersion(raw)
	return plan, nil
}
