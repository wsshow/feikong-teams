package handler

import (
	"context"
	"errors"
	"net/http"
	"unicode/utf8"

	"fkteams/internal/app/config"
	appremote "fkteams/internal/app/remote"
	"fkteams/internal/app/workspace"
	port "fkteams/internal/ports/remote"
	"github.com/gin-gonic/gin"
)

// RemoteTextHandler 为交互登录用户提供工作空间文本快照与条件保存。
func (rt *Runtime) RemoteTextHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		token, err := c.Cookie(authCookieName)
		if err != nil || c.GetHeader("Authorization") != "" {
			Fail(c, 403, "请通过 Web 登录后编辑")
			return
		}
		chain := rt.remotePrincipal(c)
		if chain == nil {
			return
		}
		user := chain[0]
		valid := func() bool {
			a := config.Get().Server.Auth
			return a.Enabled && a.Username == user.ID && validateAuthToken(token, a)
		}
		release, ok := rt.beginTask()
		if !ok {
			Fail(c, 503, "服务正在关闭")
			return
		}
		defer release()
		ctx, cancel := rt.newTaskContext(c.Request.Context())
		defer cancel()
		ctx = appremote.WithBrowserScope(ctx, browserScope(c))
		id := c.Param("workspaceID")
		if c.Request.Method == http.MethodGet {
			data, err := rt.RemoteCatalog.ReadBrowserFile(ctx, user, id, c.Query("path"))
			if err != nil {
				remoteEditError(c, err)
				return
			}
			if !utf8.Valid(data) {
				Fail(c, 422, "文件不是 UTF-8 文本")
				return
			}
			canEdit, err := rt.RemoteCatalog.CanEditText(ctx, user, id)
			if err != nil {
				remoteEditError(c, err)
				return
			}
			canCheck, err := rt.RemoteCatalog.CanCheckInBackground(ctx, user, id)
			if err != nil {
				remoteEditError(c, err)
				return
			}
			if !valid() {
				Fail(c, 403, "登录身份已变更")
				return
			}
			OK(c, gin.H{"content": string(data), "version": workspace.TextVersion(data), "can_edit": canEdit, "can_verify": canCheck})
			return
		}
		var req struct {
			Path    string  `json:"path" binding:"required"`
			Version string  `json:"expected_version" binding:"required"`
			Content *string `json:"content" binding:"required"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			Fail(c, 400, "需提供路径、文件内容和原版本")
			return
		}
		err = rt.RemoteCatalog.SaveBrowserText(ctx, user, id, req.Path, req.Version, *req.Content, valid)
		if err != nil {
			remoteEditError(c, err)
			return
		}
		OK(c, gin.H{"version": workspace.TextVersion([]byte(*req.Content))})
	}
}
func remoteEditError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, appremote.ErrConnectFirst):
		Fail(c, http.StatusPreconditionRequired, "连接服务器后即可浏览此工作空间。")
	case errors.Is(err, appremote.ErrPublishUnconfirmed):
		Fail(c, 502, "远端可能已替换文件，请对照服务器版本后再保存")
	case errors.Is(err, port.ErrDenied):
		Fail(c, 403, "工作空间权限不足")
	case errors.Is(err, workspace.ErrVersionConflict):
		Fail(c, 409, "服务器文件已更改，请对照最新版本")
	case errors.Is(err, appremote.ErrInvalidPath), errors.Is(err, appremote.ErrInvalidText), errors.Is(err, workspace.ErrInvalidVersion):
		Fail(c, 400, "文件路径、版本或文本无效")
	case errors.Is(err, port.ErrFileTooLarge):
		Fail(c, http.StatusRequestEntityTooLarge, "文件超过远程读取大小限制")
	case errors.Is(err, appremote.ErrReadCapacity):
		Fail(c, 429, "并发操作已满")
	case errors.Is(err, context.DeadlineExceeded):
		Fail(c, 504, "操作超时，请重新读取以核对服务器版本")
	default:
		Fail(c, 502, "操作未得到确认，请重新读取并检查 SFTP 权限与原子替换能力")
	}
}
