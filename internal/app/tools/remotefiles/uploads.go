package remotefiles

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"strings"

	appremote "fkteams/internal/app/remote"
	"fkteams/internal/app/tools/ask"
	d "fkteams/internal/domain/remote"
)

type uploadRecord struct {
	downloadProgress
	Target    d.UploadTarget `json:"target"`
	LocalRoot string         `json:"local_root"`
	Hashes    []string       `json:"hashes"`
	Clean     bool           `json:"clean"`
}

func (s *Transfers) saveUpload(folder string, r *uploadRecord) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return s.docs.Write(filepath.Join(folder, r.ID+".json"), data)
}
func (s *Transfers) loadUpload(folder, id string) (*uploadRecord, error) {
	var r uploadRecord
	data, err := s.docs.Read(filepath.Join(folder, id+".json"))
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(data, &r); err != nil {
		return nil, err
	}
	if r.ID != id || r.Direction != "upload" || r.Size < 0 || r.Size > d.MaxUploadParts*blockSize || int64(len(r.Hashes)) != (r.Size+blockSize-1)/blockSize || r.Received < 0 || r.Received > r.Size || r.Received != r.Size && r.Received%blockSize != 0 || r.Workspace != r.Target.Workspace.ID || r.Remote != r.Target.Path {
		return nil, errors.New("invalid upload checkpoint")
	}
	return &r, nil
}

func (s *Transfers) startUpload(ctx context.Context, agent, local string, req *transferInput) *downloadResult {
	c, chain, err := appremote.DirectAccess(ctx, agent)
	if err != nil || req == nil || s == nil || s.docs == nil {
		return dlError("需要当前浏览器连接和传输存储")
	}
	source, info, err := openUploadSource(local, req.LocalPath)
	if err != nil {
		return dlError("请选择本地工作空间内的普通文件")
	}
	defer source.Close()
	if info.Size() > d.MaxUploadParts*blockSize {
		return dlError("分块上传上限为 16 MiB")
	}
	r := &uploadRecord{downloadProgress: downloadProgress{ID: "up-" + rand.Text(), Direction: "upload", State: "ready", Local: req.LocalPath, Remote: req.RemotePath, Workspace: req.WorkspaceID, Size: info.Size()}, LocalRoot: local}
	buf := make([]byte, blockSize)
	for left := r.Size; left > 0; left -= blockSize {
		if ctx.Err() != nil {
			return dlError("上传已取消")
		}
		part := buf[:min(int64(blockSize), left)]
		if _, err := io.ReadFull(source, part); err != nil {
			return dlError("读取源文件失败")
		}
		r.Hashes = append(r.Hashes, fmt.Sprintf("%x", sha256.Sum256(part)))
	}
	r.Target, err = c.PrepareAgentUpload(ctx, agent, r.Workspace, r.Remote, func(ctx context.Context, t d.UploadTarget) bool {
		return ask.ConfirmOnce(ctx, fmt.Sprintf("将本地 %q（%d 字节）分块上传到 %q 的 %q，并允许从已核验的进度恢复？", r.Local, r.Size, t.Workspace.ID, t.Path), "开始上传")
	})
	if err != nil {
		return dlError(writeError(err))
	}
	folder := filepath.Join(s.folder(chain[0].ID), "uploads")
	unlock, err := s.locks.Acquire(ctx, folder)
	if err != nil {
		return dlError("上传已取消")
	}
	defer unlock()
	files, err := s.docs.List(folder)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return dlError("读取上传记录失败")
	}
	active := 0
	for _, file := range files {
		id := strings.TrimSuffix(filepath.Base(file), ".json")
		if !strings.HasPrefix(id, "up-") || !transferIDPattern.MatchString(strings.TrimPrefix(id, "up-")) {
			continue
		}
		old, err := s.loadUpload(folder, id)
		if err != nil {
			return dlError("读取上传记录失败")
		}
		if !old.Clean {
			active++
		}
	}
	if active >= 8 {
		return dlError("已有 8 项待完成或清理的上传")
	}
	if err := s.saveUpload(folder, r); err != nil {
		return dlError("保存上传记录失败")
	}
	return &downloadResult{downloadProgress: &r.downloadProgress}
}

func (s *Transfers) controlUpload(ctx context.Context, agent, local, action string, req *TransferRef, maxBlocks int) *downloadResult {
	c, chain, err := appremote.DirectAccess(ctx, agent)
	id := strings.TrimPrefix(req.ID, "up-")
	if err != nil || s == nil || s.docs == nil || !transferIDPattern.MatchString(id) || maxBlocks < 0 || maxBlocks > 512 {
		return dlError("上传请求无效")
	}
	folder := filepath.Join(s.folder(chain[0].ID), "uploads")
	for step := 0; ; step++ {
		unlock, err := s.locks.Acquire(ctx, filepath.Join(folder, req.ID))
		if err != nil {
			return dlError("上传中断，可以恢复")
		}
		r, err := s.loadUpload(folder, req.ID)
		if err != nil || r.LocalRoot != local || r.Workspace != req.Workspace || c.CheckAgentUpload(ctx, agent, r.Target) != nil {
			unlock()
			return dlError("上传记录或目标连接不可用")
		}
		more, message := s.uploadStep(ctx, c, agent, action, folder, id, r, step)
		unlock()
		if message != "" {
			return dlError(message)
		}
		if !more || step+1 == maxBlocks {
			return &downloadResult{downloadProgress: &r.downloadProgress}
		}
	}
}

func (s *Transfers) uploadStep(ctx context.Context, c *appremote.Catalog, agent, action, folder, id string, r *uploadRecord, step int) (bool, string) {
	if action == "remote_transfer_status" {
		return false, ""
	}
	if r.State == "completed" || r.State == "cancelled" {
		return false, s.cleanUpload(ctx, c, agent, folder, id, r)
	}
	switch action {
	case "remote_transfer_pause":
		if r.State == "publishing" {
			return false, "正在确认发布结果，请先恢复上传"
		}
		r.State = "paused"
	case "remote_transfer_cancel":
		if r.State == "publishing" {
			published, err := c.AgentUploadPublished(ctx, agent, r.Target, r.Hashes, r.Size)
			if err != nil {
				return false, "无法核对最终目标，请重新连接后重试"
			}
			if published {
				r.Verified = r.Size
				r.State = "completed"
				break
			}
		}
		if !ask.ConfirmOnce(ctx, fmt.Sprintf("取消上传到 %q 的 %q 并清理已发送的分块？", r.Workspace, r.Remote), "取消上传") {
			return false, "取消上传未确认"
		}
		r.State = "cancelled"
	case "remote_transfer_resume":
		if step > 0 && r.State == "paused" {
			return false, ""
		}
		if r.Received < r.Size {
			// 每一块都匹配创建任务时的哈希，源改变后仍可安全取消。
			source, st, err := openUploadSource(r.LocalRoot, r.Local)
			if err != nil {
				return false, "源文件不可读"
			}
			defer source.Close()
			part := make([]byte, min(int64(blockSize), r.Size-r.Received))
			index := int(r.Received / blockSize)
			if _, err := source.ReadAt(part, r.Received); err != nil || st.Size() != r.Size || fmt.Sprintf("%x", sha256.Sum256(part)) != r.Hashes[index] {
				return false, "源文件内容已改变，请取消后重新上传"
			}
			if err := c.WriteAgentUploadPart(ctx, agent, r.Target, id, index, part, r.Hashes[index]); err != nil {
				return false, "上传分块未确认，可恢复重试"
			}
			r.Received += int64(len(part))
			r.State = "ready"
		} else {
			r.State = "publishing"
			if err := s.saveUpload(folder, r); err != nil {
				return false, "保存发布检查点失败"
			}
			if err := c.FinishAgentUpload(ctx, agent, r.Target, id, r.Hashes, r.Size); err != nil {
				if errors.Is(err, fs.ErrExist) {
					r.State = "conflict"
					if e := s.saveUpload(folder, r); e != nil {
						return false, "保存上传冲突状态失败"
					}
				}
				return false, "目标发布失败，请检查文件冲突、连接和写权限"
			}
			r.Verified = r.Size
			r.State = "completed"
		}
	default:
		return false, "未知传输操作"
	}
	if err := s.saveUpload(folder, r); err != nil {
		return false, "保存上传进度失败"
	}
	if r.State == "completed" || r.State == "cancelled" {
		return false, s.cleanUpload(ctx, c, agent, folder, id, r)
	}
	return action == "remote_transfer_resume", ""
}

func (s *Transfers) cleanUpload(ctx context.Context, c *appremote.Catalog, agent, folder, id string, r *uploadRecord) string {
	if r.Clean {
		return ""
	}
	if err := c.CleanupAgentUpload(ctx, agent, r.Target, id, len(r.Hashes)); err != nil {
		return "远端暂存清理失败，可重试"
	}
	r.Clean = true
	if err := s.saveUpload(folder, r); err != nil {
		return "保存清理状态失败"
	}
	return ""
}
