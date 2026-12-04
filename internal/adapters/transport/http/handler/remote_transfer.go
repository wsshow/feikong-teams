package handler

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"

	"fkteams/internal/app/config"
	appremote "fkteams/internal/app/remote"
	"fkteams/internal/app/workspace"
	port "fkteams/internal/ports/remote"

	"github.com/gin-gonic/gin"
)

// RemoteHostUploadHandler 从当前文件浏览页接收一个有界文件。
func (rt *Runtime) RemoteHostUploadHandler(c *gin.Context) {
	rt.remoteHostTransfer(c, func(ctx context.Context, valid func() bool) (any, error) {
		header, err := c.FormFile("file")
		if err != nil {
			var limit *http.MaxBytesError
			if errors.As(err, &limit) {
				return nil, port.ErrFileTooLarge
			}
			return nil, appremote.ErrInvalidPath
		}
		if header.Size > appremote.HostTransferLimit {
			return nil, port.ErrFileTooLarge
		}
		f, err := header.Open()
		if err != nil {
			return nil, err
		}
		defer f.Close()
		data, err := io.ReadAll(io.LimitReader(f, appremote.HostTransferLimit+1))
		if err != nil {
			return nil, err
		}
		return nil, rt.RemoteCatalog.UploadHostFile(ctx, c.Param("id"), c.PostForm("path"), data, valid)
	})
}

// RemoteHostSyncHandler 预览文件同步，用户确认版本后再写入目标连接。
func (rt *Runtime) RemoteHostSyncHandler(c *gin.Context) {
	rt.remoteHostTransfer(c, func(ctx context.Context, valid func() bool) (any, error) {
		var body struct {
			Path       string `json:"path" binding:"required"`
			TargetHost string `json:"target_host" binding:"required"`
			TargetPath string `json:"target_path" binding:"required"`
			Version    string `json:"version"`
		}
		if err := c.ShouldBindJSON(&body); err != nil {
			return nil, appremote.ErrInvalidPath
		}
		return rt.RemoteCatalog.SyncHostFile(ctx, appremote.HostFileSync{
			SourceHost: c.Param("id"), SourcePath: body.Path,
			TargetHost: body.TargetHost, TargetPath: body.TargetPath, Version: body.Version,
		}, valid)
	})
}

func (rt *Runtime) remoteHostTransfer(c *gin.Context, run func(context.Context, func() bool) (any, error)) {
	token, err := c.Cookie(authCookieName)
	scope := browserScope(c)
	if err != nil || scope == "" || c.GetHeader("Authorization") != "" {
		Fail(c, http.StatusForbidden, "请在当前浏览器登录并连接服务器")
		return
	}
	release, accepted := rt.beginTask()
	if !accepted {
		Fail(c, http.StatusServiceUnavailable, "服务正在关闭")
		return
	}
	defer release()
	ctx, cancel := rt.newTaskContext(c.Request.Context())
	defer cancel()
	ctx = appremote.WithBrowserScope(ctx, scope)
	actor := port.AdminAuditActor(ctx)
	valid := func() bool {
		auth := config.Get().Server.Auth
		return auth.Enabled && auth.Username == actor.ID && auth.Validate() == nil && validateAuthToken(token, auth)
	}
	result, err := run(ctx, valid)
	switch {
	case err == nil:
		if !valid() {
			Fail(c, http.StatusForbidden, "登录身份已变更")
			return
		}
		OK(c, result)
	case errors.Is(err, appremote.ErrInvalidPath):
		Fail(c, http.StatusBadRequest, "请检查服务器及绝对文件路径")
	case errors.Is(err, appremote.ErrConnectFirst):
		Fail(c, http.StatusPreconditionRequired, "请先在当前浏览器连接服务器")
	case errors.Is(err, port.ErrDenied):
		Fail(c, http.StatusForbidden, "当前浏览器没有此服务器的连接")
	case errors.Is(err, port.ErrFileTooLarge):
		Fail(c, http.StatusRequestEntityTooLarge, "单个文件不能超过 1 MiB")
	case errors.Is(err, port.ErrAtomicCreateUnavailable):
		Fail(c, http.StatusUnprocessableEntity, "服务器不支持安全新建文件所需的 SFTP 硬链接")
	case errors.Is(err, appremote.ErrPublishUnconfirmed):
		Fail(c, http.StatusBadGateway, "写入结果未确认，请刷新目标目录核对")
	case errors.Is(err, workspace.ErrVersionConflict):
		Fail(c, http.StatusConflict, "源文件、目标文件或连接已变化，请重新检查目标")
	case errors.Is(err, fs.ErrExist):
		Fail(c, http.StatusConflict, "目标文件已存在")
	case errors.Is(err, fs.ErrNotExist):
		Fail(c, http.StatusNotFound, "文件或上级目录不存在")
	case errors.Is(err, appremote.ErrReadCapacity):
		Fail(c, http.StatusTooManyRequests, "并发文件操作已满，请稍后重试")
	case errors.Is(err, context.DeadlineExceeded):
		Fail(c, http.StatusGatewayTimeout, "文件操作超时，请刷新目录核对结果")
	default:
		Fail(c, http.StatusBadGateway, "文件操作失败，请检查路径和 SSH 账号权限")
	}
}
