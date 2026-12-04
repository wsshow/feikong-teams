package remotefiles

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	appremote "fkteams/internal/app/remote"
	"fkteams/internal/app/tools/ask"
	d "fkteams/internal/domain/remote"
	rt "fkteams/internal/ports/runtime"
	"fkteams/internal/ports/storage"
	"fkteams/internal/runtime/pathguard"
	"fkteams/internal/runtime/resources"
)

const blockSize = 1 << 20

// Transfers 协调已授权的分块传输，持久保存检查点并串行处理同一任务。
type Transfers struct {
	docs  storage.Documents
	dir   string
	locks resources.KeyedLocks
}

// NewTransfers 绑定实例自己的记录存储和私有暂存目录。
func NewTransfers(docs storage.Documents, dir string) *Transfers {
	return &Transfers{docs: docs, dir: dir}
}

type downloadProgress struct {
	Direction string `json:"direction,omitempty"`
	ID        string `json:"transfer_id"`
	Workspace string `json:"workspace_id"`
	Remote    string `json:"remote_path"`
	Local     string `json:"local_path"`
	State     string `json:"state"`
	Size      int64  `json:"total_bytes"`
	Received  int64  `json:"received_bytes"`
	Verified  int64  `json:"verified_bytes"`
}
type downloadRecord struct {
	downloadProgress
	Snapshot    d.FileSnapshot `json:"source"`
	LocalRoot   string         `json:"local_root"`
	Parts       []string       `json:"parts"`
	PublishTemp string         `json:"publish_temp,omitempty"`
}
type downloadResult struct {
	*downloadProgress
	ErrorMessage string `json:"error_message,omitempty"`
}
type resumeInput struct {
	TransferRef
	MaxBlocks int `json:"max_blocks,omitempty" jsonschema:"description=本次接收或核验的数据块上限，省略时处理至完成"`
}

// TransferRef 指向一个工作空间内的可恢复传输。
type TransferRef struct {
	ID        string `json:"transfer_id" jsonschema:"required"`
	Workspace string `json:"workspace_id" jsonschema:"required"`
}

var transferIDPattern = regexp.MustCompile(`^[A-Z2-7]{26,64}$`)

func (s *Transfers) folder(user string) string {
	return filepath.Join(s.dir, fmt.Sprintf("%x", sha256.Sum256([]byte(user))))
}
func (s *Transfers) save(folder string, r *downloadRecord) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return s.docs.Write(filepath.Join(folder, r.ID+".json"), data)
}
func (s *Transfers) load(folder, id string) (*downloadRecord, error) {
	data, err := s.docs.Read(filepath.Join(folder, id+".json"))
	if err != nil {
		return nil, err
	}
	var r downloadRecord
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, err
	}
	if r.PublishTemp != "" && (!strings.HasPrefix(r.PublishTemp, ".fkteams-") || !transferIDPattern.MatchString(strings.TrimPrefix(r.PublishTemp, ".fkteams-"))) {
		return nil, errors.New("invalid staging name")
	}
	if r.ID != id || r.Size < 0 || r.Size > 256<<20 || r.Received < 0 || r.Received > r.Size || r.Verified < 0 || r.Verified > r.Received || int64(len(r.Parts)) != (r.Received+blockSize-1)/blockSize {
		return nil, errors.New("invalid download checkpoint")
	}
	return &r, nil
}
func progress(r *downloadRecord) *downloadResult {
	p := r.downloadProgress
	return &downloadResult{downloadProgress: &p}
}
func dlError(message string) *downloadResult { return &downloadResult{ErrorMessage: message} }

func downloadParent(dir, name string) (*os.Root, string, error) {
	root, local, err := openTransferRoot(dir, name)
	if err != nil {
		return nil, "", err
	}
	defer root.Close()
	parent := filepath.Dir(local)
	if err := pathguard.RejectRootSymlinkComponents(root, parent); err != nil {
		return nil, "", err
	}
	handle, err := root.OpenRoot(parent)
	return handle, filepath.Base(local), err
}

func (s *Transfers) start(ctx context.Context, agent, local string, req *transferInput) *downloadResult {
	c, chain, err := appremote.DirectAccess(ctx, agent)
	if err != nil || req == nil || s == nil || s.docs == nil {
		return dlError("当前会话没有可用的下载存储或连接")
	}
	parent, name, err := downloadParent(local, req.LocalPath)
	if err != nil {
		return dlError("请选择已存在的本地工作空间目录")
	}
	defer parent.Close()
	if _, err := parent.Lstat(name); !errors.Is(err, fs.ErrNotExist) {
		return dlError("本地目标已存在或不可访问")
	}
	block, err := c.ReadAgentBlock(ctx, agent, req.WorkspaceID, req.RemotePath, 0, 0)
	if err != nil || block.Snapshot.Size > 256<<20 {
		return dlError("源文件不可读，分块下载支持不超过 256 MiB 的普通文件")
	}
	q := fmt.Sprintf("把 %q 的 %q 分块下载到本地工作空间 %q，共 %d 字节，并允许从已核对的检查点续传？", req.WorkspaceID, req.RemotePath, req.LocalPath, block.Snapshot.Size)
	if !ask.ConfirmOnce(ctx, q, "开始下载") {
		return dlError("下载未确认")
	}
	if !c.HasAgentConnection(ctx, agent, req.WorkspaceID) {
		return dlError("工作空间连接或权限已变化")
	}
	folder := s.folder(chain[0].ID)
	release, err := s.locks.Acquire(ctx, folder)
	if err != nil {
		return dlError("下载已取消")
	}
	defer release()
	// 尚未发布的任务占用独立名额，避免积累没有消费者的临时文件。
	files, err := s.docs.List(folder)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return dlError("无法读取下载记录")
	}
	active := 0
	for _, p := range files {
		base := filepath.Base(p)
		id := base[:len(base)-len(filepath.Ext(base))]
		if !transferIDPattern.MatchString(id) {
			continue
		}
		old, err := s.load(folder, id)
		if err != nil {
			return dlError("无法核对下载记录")
		}
		if old.State != "completed" && old.State != "cancelled" {
			active++
		}
	}
	if active >= 8 {
		return dlError("已有 8 项未完成下载，请完成或取消后再开始")
	}
	r := &downloadRecord{downloadProgress: downloadProgress{ID: rand.Text(), Workspace: req.WorkspaceID, Remote: req.RemotePath, Local: req.LocalPath, Size: block.Snapshot.Size, State: "ready"}, Snapshot: block.Snapshot, LocalRoot: local}
	if err := s.save(folder, r); err != nil {
		return dlError("下载记录保存失败")
	}
	return progress(r)
}

func (s *Transfers) control(ctx context.Context, agent, local, action string, req *TransferRef, maxBlocks int) *downloadResult {
	if req != nil && strings.HasPrefix(req.ID, "up-") {
		return s.controlUpload(ctx, agent, local, action, req, maxBlocks)
	}
	c, chain, err := appremote.DirectAccess(ctx, agent)
	if err != nil || req == nil || !transferIDPattern.MatchString(req.ID) || s == nil || s.docs == nil {
		return dlError("下载记录不可用")
	}
	if maxBlocks < 0 || maxBlocks > 512 {
		return dlError("每次最多处理 512 个数据块")
	}
	if !c.HasAgentConnection(ctx, agent, req.Workspace) {
		return dlError("工作空间访问未授权")
	}
	folder := s.folder(chain[0].ID)
	first := true
	for {
		release, err := s.locks.Acquire(ctx, filepath.Join(folder, req.ID))
		if err != nil {
			return dlError("下载中断，可查询已保存进度")
		}
		r, err := s.load(folder, req.ID)
		if err != nil || r.Workspace != req.Workspace || r.LocalRoot != local {
			release()
			return dlError("下载记录不可用")
		}
		result, more := s.step(ctx, c, agent, folder, action, r, first)
		release()
		if !more || maxBlocks == 1 {
			return result
		}
		if maxBlocks > 1 {
			maxBlocks--
		}
		first = false
	}
}

func (s *Transfers) step(ctx context.Context, c *appremote.Catalog, agent, folder, action string, r *downloadRecord, first bool) (*downloadResult, bool) {
	stage := filepath.Join(folder, r.ID)
	if action == "remote_transfer_status" {
		return progress(r), false
	}
	if r.State == "completed" || r.State == "cancelled" {
		if err := s.cleanup(folder, r, stage); err != nil {
			return dlError("任务已结束，暂存清理失败"), false
		}
		return progress(r), false
	}
	// 原子发布可能已经完成，即使随后源文件发生变化也能恢复终态。
	if r.State == "publishing" {
		parent, name, err := downloadParent(r.LocalRoot, r.Local)
		if err != nil {
			return dlError("本地目录不可访问，无法核对发布状态"), false
		}
		dest, de := parent.Lstat(name)
		tmp, te := parent.Lstat(r.PublishTemp)
		parent.Close()
		if de == nil && te == nil && dest.Mode().IsRegular() && os.SameFile(dest, tmp) {
			if err = s.complete(folder, stage, r); err != nil {
				return dlError("无法保存已完成状态"), false
			}
			return progress(r), false
		}
	}
	if action == "remote_transfer_cancel" {
		if !ask.ConfirmOnce(ctx, fmt.Sprintf("取消下载 %q 并清理已接收的分块？", r.Local), "取消下载") {
			return dlError("取消操作未确认"), false
		}
		r.State = "cancelled"
		if s.save(folder, r) != nil || s.cleanup(folder, r, stage) != nil {
			return dlError("取消状态或清理结果未确认"), false
		}
		return progress(r), false
	}
	if action == "remote_transfer_pause" {
		if r.State == "publishing" {
			return dlError("文件正在发布，请核对最终状态"), false
		}
		r.State = "paused"
		if err := s.save(folder, r); err != nil {
			return dlError("暂停状态保存失败"), false
		}
		return progress(r), false
	}
	if action != "remote_transfer_resume" {
		return dlError("未知传输操作"), false
	}
	if r.State == "paused" && !first {
		return progress(r), false
	}

	if r.State != "publishing" {
		r.State = "ready"
	}
	verify := r.Received == r.Size
	offset := r.Received
	if verify {
		offset = r.Verified
	}
	n := int(min(int64(blockSize), r.Size-offset))
	block, err := c.ReadAgentBlock(ctx, agent, r.Workspace, r.Remote, offset, n)
	if err != nil || block.Snapshot != r.Snapshot || len(block.Data) != n {
		return dlError("连接、源文件或权限已变化，已保留检查点"), false
	}
	if n == 0 {
		if err := s.publish(ctx, c, agent, folder, stage, r); err != nil {
			return dlError("本地发布未确认，请检查同名目标和下载状态"), false
		}
		return progress(r), false
	}
	sum := sha256.Sum256(block.Data)
	hash := hex.EncodeToString(sum[:])
	idx := int(offset / blockSize)
	if verify {
		if idx >= len(r.Parts) || hash != r.Parts[idx] {
			return dlError("源文件内容已改变，请取消旧下载后重新开始"), false
		}
		r.Verified += int64(n)
	} else {
		private, err := s.stageRoot(folder, r.ID)
		if err != nil {
			return dlError("暂存目录不可用"), false
		}
		defer private.Close()
		if err := writeDownloadPart(private, idx, block.Data); err != nil {
			return dlError("写入分块失败"), false
		}
		r.Parts = append(r.Parts, hash)
		r.Received += int64(n)
	}
	if err := s.save(folder, r); err != nil {
		return dlError("检查点保存失败"), false
	}
	return progress(r), true
}

func (s *Transfers) privateRoot() (*os.Root, error) {
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(s.dir)
	if err != nil || !info.IsDir() {
		return nil, fs.ErrInvalid
	}
	return os.OpenRoot(s.dir)
}

func (s *Transfers) stageRoot(folder, id string) (*os.Root, error) {
	root, err := s.privateRoot()
	if err != nil {
		return nil, err
	}
	defer root.Close()
	relative := filepath.Join(filepath.Base(folder), id)
	if err := pathguard.EnsureRootDirectory(root, relative, 0700); err != nil {
		return nil, err
	}
	return root.OpenRoot(relative)
}

func writeDownloadPart(stage *os.Root, idx int, data []byte) error {
	name := fmt.Sprintf("%06d.part", idx)
	tmp := ".part-" + rand.Text()
	f, err := stage.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer stage.Remove(tmp)
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return stage.Rename(tmp, name)
}

func (s *Transfers) cleanup(folder string, r *downloadRecord, stage string) error {
	if r.PublishTemp != "" {
		parent, _, err := downloadParent(r.LocalRoot, r.Local)
		if err != nil {
			return err
		}
		defer parent.Close()
		if err := parent.Remove(r.PublishTemp); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	private, err := s.privateRoot()
	if err != nil {
		return err
	}
	defer private.Close()
	owner := filepath.Base(folder)
	if err := pathguard.RejectRootSymlinkComponents(private, owner); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := private.RemoveAll(filepath.Join(owner, filepath.Base(stage))); err != nil {
		return err
	}
	if r.PublishTemp != "" {
		r.PublishTemp = ""
		return s.save(folder, r)
	}
	return nil
}

func (s *Transfers) publish(ctx context.Context, c *appremote.Catalog, agent, folder, stage string, r *downloadRecord) error {
	parent, name, err := downloadParent(r.LocalRoot, r.Local)
	if err != nil {
		return err
	}
	defer parent.Close()
	if r.State == "publishing" {
		if _, err := parent.Lstat(name); !errors.Is(err, fs.ErrNotExist) {
			return fs.ErrExist
		}
		_, te := parent.Lstat(r.PublishTemp)
		if te == nil {
			if err := parent.Remove(r.PublishTemp); err != nil {
				return err
			}
		} else if !errors.Is(te, fs.ErrNotExist) {
			return te
		}
	}
	if _, err := parent.Lstat(name); !errors.Is(err, fs.ErrNotExist) {
		return fs.ErrExist
	}
	r.PublishTemp = ".fkteams-" + rand.Text()
	r.State = "publishing"
	if err := s.save(folder, r); err != nil {
		return err
	}
	out, err := parent.OpenFile(r.PublishTemp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	private, openErr := s.stageRoot(folder, r.ID)
	if openErr != nil {
		_ = out.Close()
		return openErr
	}
	defer private.Close()
	for i, hash := range r.Parts {
		if err = ctx.Err(); err != nil {
			break
		}
		part := fmt.Sprintf("%06d.part", i)
		if err = pathguard.RejectRootSymlinkComponents(private, part); err != nil {
			break
		}
		f, openErr := private.Open(part)
		if openErr != nil {
			err = openErr
			break
		}
		h := sha256.New()
		n, copyErr := io.Copy(io.MultiWriter(out, h), io.LimitReader(f, blockSize+1))
		err = errors.Join(copyErr, f.Close())
		if err != nil {
			break
		}
		if n != min(int64(blockSize), r.Size-int64(i)*blockSize) || hex.EncodeToString(h.Sum(nil)) != hash {
			err = errors.New("download block integrity mismatch")
			break
		}
	}
	if err == nil {
		err = out.Sync()
	}
	if err = errors.Join(err, out.Close()); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = c.PublishAgentDownload(ctx, agent, r.Snapshot, func() error { return parent.Link(r.PublishTemp, name) }); err != nil {
		return err
	}
	return s.complete(folder, stage, r)
}
func (s *Transfers) complete(folder, stage string, r *downloadRecord) error {
	r.State = "completed"
	if err := s.save(folder, r); err != nil {
		return err
	}
	return s.cleanup(folder, r, stage)
}

func (s *Transfers) tools(agent, root string) []rt.ToolDefinition {
	defs := []rt.ToolDefinition{{Name: "remote_download_start", Description: "确认后登记可恢复的下载（至多 256 MiB）。用返回的 transfer_id 继续下载。", Handler: func(ctx context.Context, req *transferInput) (*downloadResult, error) {
		return s.start(ctx, agent, root, req), nil
	}}}
	defs = append(defs, rt.ToolDefinition{Name: "remote_upload_start", Description: "确认后分块上传本地普通文件（至多 16 MiB），用传输标识查询、暂停、恢复或取消。", Handler: func(ctx context.Context, req *transferInput) (*downloadResult, error) {
		return s.startUpload(ctx, agent, root, req), nil
	}})
	defs = append(defs, rt.ToolDefinition{Name: "remote_transfer_resume", Description: "从持久检查点继续传输及核验，可指定本次最多处理多少块。", Handler: func(ctx context.Context, req *resumeInput) (*downloadResult, error) {
		if req == nil {
			return dlError("需要下载标识和工作空间"), nil
		}
		return s.control(ctx, agent, root, "remote_transfer_resume", &req.TransferRef, req.MaxBlocks), nil
	}})
	for _, spec := range []struct{ name, description string }{
		{"remote_transfer_status", "查询自己的上传或下载状态与字节数。"},
		{"remote_transfer_pause", "在分块边界暂停传输，保留进度。"},
		{"remote_transfer_cancel", "确认后取消传输并释放暂存文件。"},
	} {
		defs = append(defs, rt.ToolDefinition{Name: spec.name, Description: spec.description, Handler: func(ctx context.Context, req *TransferRef) (*downloadResult, error) {
			return s.control(ctx, agent, root, spec.name, req, 0), nil
		}})
	}
	return defs
}
