package handler

import (
	"context"
	"errors"
	"fkteams/internal/app/config"
	appremote "fkteams/internal/app/remote"
	"fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
	"github.com/gin-gonic/gin"
	"mime"
	"net/http"
	"path"
)

func (rt *Runtime) remotePrincipal(c *gin.Context) []remote.Principal {
	c.Header("Cache-Control", "no-store")
	auth := config.Get().Server.Auth
	if !auth.Enabled {
		Fail(c, http.StatusUnauthorized, "请在「配置 → 服务 → Web 认证」中启用认证，再登录非空小队查看远程服务器。")
		return nil
	}
	if auth.Validate() != nil || !validateAuthToken(RequestAuthToken(c), auth) {
		Fail(c, http.StatusUnauthorized, "请先登录非空小队，再访问远程服务器。")
		return nil
	}
	if rt.RemoteCatalog == nil {
		Fail(c, http.StatusServiceUnavailable, "远程资源目录不可用")
		return nil
	}
	return []remote.Principal{{Kind: "user", ID: auth.Username}}
}

// RemoteFileHandler 以附件形式返回已连接主机上的有界文件。
func (rt *Runtime) RemoteFileHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		chain := rt.remotePrincipal(c)
		if chain == nil {
			return
		}
		release, accepted := rt.beginTask()
		if !accepted {
			Fail(c, http.StatusServiceUnavailable, "服务正在关闭")
			return
		}
		defer release()
		readCtx, cancel := rt.newTaskContext(c.Request.Context())
		defer cancel()
		name := c.Query("path")
		data, err := rt.RemoteCatalog.ReadHostFile(appremote.WithBrowserScope(readCtx, browserScope(c)), chain, c.Param("id"), name)
		if err != nil {
			switch {
			case errors.Is(err, appremote.ErrConnectFirst):
				Fail(c, http.StatusPreconditionRequired, "连接服务器后即可浏览文件。")
			case errors.Is(err, port.ErrDenied):
				Fail(c, http.StatusForbidden, "当前浏览器没有此服务器的连接")
			case errors.Is(err, appremote.ErrInvalidPath):
				Fail(c, http.StatusBadRequest, "请输入服务器上的规范绝对路径")
			case errors.Is(err, port.ErrFileTooLarge):
				Fail(c, http.StatusRequestEntityTooLarge, "文件超过远程读取大小限制")
			case errors.Is(err, appremote.ErrReadCapacity):
				Fail(c, http.StatusTooManyRequests, "并发读取已满，请稍后重试")
			case errors.Is(err, context.DeadlineExceeded):
				Fail(c, http.StatusGatewayTimeout, "远程读取超时")
			default:
				Fail(c, http.StatusBadGateway, "远程读取失败，请检查连接身份、文件类型及大小")
			}
			return
		}
		if current := rt.remotePrincipal(c); current == nil {
			return
		} else if current[0] != chain[0] {
			Fail(c, http.StatusForbidden, "登录身份已变更")
			return
		}
		c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(name)}))
		c.Header("X-Content-Type-Options", "nosniff")
		c.Data(http.StatusOK, "application/octet-stream", data)
	}
}

// RemoteDirectoryHandler 向已登录用户返回当前服务器目录的一页条目。
func (rt *Runtime) RemoteDirectoryHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		if _, err := c.Cookie(authCookieName); err != nil || c.GetHeader("Authorization") != "" {
			Fail(c, http.StatusForbidden, "请通过 Web 登录后浏览服务器文件")
			return
		}
		chain := rt.remotePrincipal(c)
		if chain == nil {
			return
		}
		release, accepted := rt.beginTask()
		if !accepted {
			Fail(c, 503, "服务正在关闭")
			return
		}
		defer release()
		ctx, cancel := rt.newTaskContext(c.Request.Context())
		defer cancel()
		ctx = appremote.WithBrowserScope(ctx, browserScope(c))
		page, err := rt.RemoteCatalog.ListHostDirectory(ctx, chain, c.Param("id"), c.DefaultQuery("path", "/"), c.Query("after"))
		if err != nil {
			remoteDirectoryError(c, err, "无法读取目录，请检查服务器连接和 SSH 权限")
			return
		}
		OK(c, page)
	}
}

func remoteDirectoryError(c *gin.Context, err error, fallback string) {
	switch {
	case errors.Is(err, appremote.ErrConnectFirst):
		Fail(c, http.StatusPreconditionRequired, "请先连接服务器")
	case errors.Is(err, port.ErrRootParentMissing):
		Fail(c, http.StatusConflict, "上级目录不存在")
	case errors.Is(err, port.ErrRootInvalid):
		Fail(c, http.StatusUnprocessableEntity, "路径包含符号链接或同名文件，请选择实际目录")
	case errors.Is(err, port.ErrDirectoryMissing):
		Fail(c, http.StatusNotFound, "目录已不存在，请返回上级目录并刷新")
	case errors.Is(err, port.ErrDirectoryPermission):
		Fail(c, http.StatusForbidden, "服务器拒绝访问，请检查 SSH 登录用户的目录权限")
	case errors.Is(err, port.ErrDenied):
		Fail(c, http.StatusForbidden, "当前浏览器无权访问此服务器")
	case errors.Is(err, appremote.ErrInvalidPath):
		Fail(c, http.StatusBadRequest, "目录路径无效")
	case errors.Is(err, appremote.ErrReadCapacity):
		Fail(c, http.StatusTooManyRequests, "服务器繁忙，请稍后重试")
	case errors.Is(err, context.DeadlineExceeded):
		Fail(c, http.StatusGatewayTimeout, "远程目录操作超时")
	default:
		Fail(c, http.StatusBadGateway, fallback)
	}
}

func (rt *Runtime) withBrowserRemoteCaller(ctx context.Context, c *gin.Context, agent string) context.Context {
	scope := browserScope(c)
	if scope == "" {
		return rt.withRemoteCaller(ctx, RequestAuthToken(c), agent)
	}
	ctx = rt.withRemoteCaller(appremote.WithBrowserScope(ctx, scope), RequestAuthToken(c), agent)
	// 对话复用 SSH 连接需通过相同的 Cookie 登录和同源检查。
	if checkBrowserOwnerOrigin(c.Request) == nil {
		ctx = appremote.WithBrowserEditOwner(ctx)
	}
	return ctx
}

// 在 Runner 解析完成后绑定用户，避免缓存声明捕获会话身份。
func (rt *Runtime) withRemoteCaller(ctx context.Context, token, agent string) context.Context {
	auth := config.Get().Server.Auth
	if agent == "" || rt.RemoteCatalog == nil || !auth.Enabled || auth.Validate() != nil || !validateAuthToken(token, auth) {
		return ctx
	}
	user := auth.Username
	return appremote.WithDirectAccess(ctx, rt.RemoteCatalog, user, agent, func() bool {
		current := config.Get().Server.Auth
		return current.Enabled && current.Username == user && current.Validate() == nil && validateAuthToken(token, current)
	})
}
