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
	"strings"
)

// RemoteWorkspacesHandler 返回已登录用户获准访问的工作空间。
func (rt *Runtime) RemoteWorkspacesHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		chain := rt.remotePrincipal(c)
		if chain == nil {
			return
		}
		spaces, err := rt.RemoteCatalog.Visible(c.Request.Context(), chain)
		if err != nil {
			Fail(c, http.StatusInternalServerError, "读取远程工作空间失败")
			return
		}
		OK(c, spaces)
	}
}

func (rt *Runtime) remotePrincipal(c *gin.Context) []remote.Principal {
	c.Header("Cache-Control", "no-store")
	if token := readBearer(c); appremote.IsReadKey(token) {
		if !isRemoteReadRoute(c) || rt.RemoteCatalog == nil {
			Fail(c, http.StatusForbidden, "凭据仅支持远程读取")
			return nil
		}
		p, err := rt.RemoteCatalog.ReadKeyPrincipal(c.Request.Context(), token)
		if err != nil {
			Fail(c, http.StatusUnauthorized, "只读凭据无效或已过期")
			return nil
		}
		return []remote.Principal{p}
	}
	auth := config.Get().Server.Auth
	if !auth.Enabled {
		Fail(c, http.StatusUnauthorized, "请在「配置 → 服务 → Web 认证」中启用认证，再登录非空小队查看远程工作空间。")
		return nil
	}
	if auth.Validate() != nil || !validateAuthToken(RequestAuthToken(c), auth) {
		Fail(c, http.StatusUnauthorized, "请先登录非空小队，再访问远程工作空间。")
		return nil
	}
	if rt.RemoteCatalog == nil {
		Fail(c, http.StatusServiceUnavailable, "远程资源目录不可用")
		return nil
	}
	return []remote.Principal{{Kind: "user", ID: auth.Username}}
}

// RemoteFileHandler 以附件形式返回已授权工作空间内的有界文件。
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
		var data []byte
		var err error
		if _, cookieErr := c.Cookie(authCookieName); cookieErr == nil && c.GetHeader("Authorization") == "" {
			data, err = rt.RemoteCatalog.ReadBrowserFile(appremote.WithBrowserScope(readCtx, browserScope(c)), chain[0], c.Param("workspaceID"), name)
		} else {
			data, err = rt.RemoteCatalog.ReadFile(readCtx, chain, c.Param("workspaceID"), name)
		}
		if err != nil {
			switch {
			case errors.Is(err, appremote.ErrConnectFirst):
				Fail(c, http.StatusPreconditionRequired, "连接服务器后即可浏览此工作空间。")
			case errors.Is(err, port.ErrDenied):
				Fail(c, http.StatusForbidden, "工作空间不可访问")
			case errors.Is(err, appremote.ErrInvalidPath):
				Fail(c, http.StatusBadRequest, "请输入工作空间内的相对文件路径")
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

// RemoteDirectoryHandler 向交互登录用户返回已授权目录的一页条目。
func (rt *Runtime) RemoteDirectoryHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		if _, err := c.Cookie(authCookieName); err != nil || c.GetHeader("Authorization") != "" {
			Fail(c, http.StatusForbidden, "请通过 Web 登录后浏览工作空间")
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
		page, err := rt.RemoteCatalog.ListBrowserDirectory(appremote.WithBrowserScope(ctx, browserScope(c)), chain[0], c.Param("workspaceID"), c.Query("path"), c.Query("after"))
		if err != nil {
			switch {
			case errors.Is(err, appremote.ErrConnectFirst):
				Fail(c, http.StatusPreconditionRequired, "连接服务器后即可浏览此工作空间。")
			case errors.Is(err, appremote.ErrInvalidPath):
				Fail(c, 400, "目录路径无效")
			case errors.Is(err, port.ErrDenied):
				Fail(c, 403, "无法读取目录，请检查工作空间权限与服务器读取身份")
			case errors.Is(err, appremote.ErrReadCapacity):
				Fail(c, 429, "读取繁忙，请稍后重试")
			case errors.Is(err, context.DeadlineExceeded):
				Fail(c, 504, "读取目录超时")
			default:
				Fail(c, 502, "无法读取目录，请检查服务器连接、读取身份和目录权限")
			}
			return
		}
		if current := rt.remotePrincipal(c); current == nil {
			return
		} else if current[0] != chain[0] {
			Fail(c, 403, "登录身份已变更")
			return
		}
		OK(c, page)
	}
}

// RemoteGrantHandler 以经过认证的管理员身份在线变更远程资源读取授权。
func (rt *Runtime) RemoteGrantHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		chain := rt.remotePrincipal(c)
		if chain == nil {
			return
		}
		var req struct {
			Subject remote.Principal `json:"subject"`
			Allow   *bool            `json:"allow"`
		}
		if err := c.ShouldBindJSON(&req); err != nil || req.Allow == nil {
			Fail(c, http.StatusBadRequest, "需提供授权主体与 allow 布尔值")
			return
		}
		err := rt.RemoteCatalog.ManageReadGrant(c.Request.Context(), chain[0], c.Param("workspaceID"), req.Subject, *req.Allow)
		switch {
		case err == nil:
			OK(c, nil)
		case errors.Is(err, port.ErrDenied):
			Fail(c, http.StatusForbidden, "需要远程授权管理权限")
		case errors.Is(err, appremote.ErrInvalidGrant):
			Fail(c, http.StatusBadRequest, "无效的工作空间或授权主体")
		default:
			Fail(c, http.StatusConflict, "授权未保存，请确认工作空间存在")
		}
	}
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

func readBearer(c *gin.Context) string {
	token, ok := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
	if !ok {
		return ""
	}
	return token
}

func isRemoteReadRoute(c *gin.Context) bool {
	if c.Request.Method != http.MethodGet {
		return false
	}
	switch c.FullPath() {
	case "/api/fkteams/remote/workspaces", "/api/fkteams/remote/workspaces/:workspaceID/file":
		return true
	default:
		return false
	}
}

// HandleRemoteReadKey 仅将合法只读凭据交给指定的读取路由。
func (rt *Runtime) HandleRemoteReadKey(c *gin.Context) bool {
	token := readBearer(c)
	if !appremote.IsReadKey(token) {
		return false
	}
	if rt.remotePrincipal(c) == nil {
		c.Abort()
		return true
	}
	c.Next()
	return true
}

// RemoteGrantInventoryHandler 返回管理视图所需的工作空间与读取授权。
func (rt *Runtime) RemoteGrantInventoryHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		chain := rt.remotePrincipal(c)
		if chain == nil {
			return
		}
		groups, err := rt.RemoteCatalog.ManagedGrants(c.Request.Context(), chain[0])
		if errors.Is(err, port.ErrDenied) {
			Fail(c, http.StatusForbidden, "需要远程授权管理权限")
			return
		}
		if err != nil {
			Fail(c, http.StatusInternalServerError, "读取工作空间授权失败")
			return
		}
		OK(c, groups)
	}
}
