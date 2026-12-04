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
		if host := c.Param("id"); host != "" {
			data, err = rt.RemoteCatalog.ReadHostFile(appremote.WithBrowserScope(readCtx, browserScope(c)), chain, host, name)
		} else if _, cookieErr := c.Cookie(authCookieName); cookieErr == nil && c.GetHeader("Authorization") == "" {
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
		ctx = appremote.WithBrowserScope(ctx, browserScope(c))
		var page *remote.DirectoryPage
		var err error
		if host := c.Param("id"); host != "" {
			page, err = rt.RemoteCatalog.ListHostDirectory(ctx, chain, host, c.DefaultQuery("path", "/"), c.Query("after"))
		} else {
			page, err = rt.RemoteCatalog.ListBrowserDirectory(ctx, chain[0], c.Param("workspaceID"), c.Query("path"), c.Query("after"))
		}
		if current := rt.remotePrincipal(c); current == nil {
			return
		} else if current[0] != chain[0] {
			Fail(c, 403, "登录身份已变更")
			return
		}
		if err != nil {
			if missing, ok := err.(*appremote.MissingWorkspaceRoot); ok {
				c.JSON(http.StatusNotFound, Response{Code: 1, ErrorCode: "workspace_root_missing", Message: "工作空间根目录不存在", Data: missing})
			} else {
				remoteDirectoryError(c, err, "无法读取目录，请检查服务器连接和读取身份")
			}
			return
		}
		OK(c, page)
	}
}

func remoteDirectoryError(c *gin.Context, err error, fallback string) {
	switch {
	case errors.Is(err, appremote.ErrConnectFirst):
		Fail(c, http.StatusPreconditionRequired, "请先连接服务器")
	case errors.Is(err, appremote.ErrRootChanged):
		Fail(c, http.StatusConflict, "工作空间的主机或目录已变更，请刷新工作空间后重试")
	case errors.Is(err, port.ErrRootParentMissing):
		Fail(c, http.StatusConflict, "上级目录不存在，请更正工作空间路径，或先在服务器上创建上级目录")
	case errors.Is(err, port.ErrRootInvalid):
		Fail(c, http.StatusUnprocessableEntity, "工作空间路径包含符号链接或同名文件，请选择实际目录")
	case errors.Is(err, port.ErrDirectoryMissing):
		Fail(c, http.StatusNotFound, "目录已不存在，请返回上级目录并刷新")
	case errors.Is(err, port.ErrDirectoryPermission):
		Fail(c, http.StatusForbidden, "服务器拒绝访问，请检查 SSH 登录用户的目录权限")
	case errors.Is(err, port.ErrDenied):
		Fail(c, http.StatusForbidden, "当前账号无权访问此工作空间")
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

func (rt *Runtime) createRemoteWorkspaceRoot(c *gin.Context) {
	token, err := c.Cookie(authCookieName)
	if err != nil || c.GetHeader("Authorization") != "" {
		Fail(c, http.StatusForbidden, "请通过 Web 登录后创建工作空间目录")
		return
	}
	var expected appremote.MissingWorkspaceRoot
	if err := c.ShouldBindJSON(&expected); err != nil || expected.ID != c.Param("id") || expected.Root == "" || expected.HostID == "" || expected.Address == "" {
		Fail(c, http.StatusBadRequest, "请确认要创建目录的工作空间、主机与路径")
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
	user := port.AdminAuditActor(ctx)
	valid := func() bool {
		auth := config.Get().Server.Auth
		return auth.Enabled && auth.Username == user.ID && validateAuthToken(token, auth)
	}
	err = rt.RemoteCatalog.CreateBrowserRoot(appremote.WithBrowserScope(ctx, browserScope(c)), user, expected.ID, expected, valid)
	if err != nil {
		remoteDirectoryError(c, err, "创建目录失败，请检查服务器连接和上级目录的写入权限")
		return
	}
	OK(c, nil)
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

func (rt *Runtime) withBrowserRemoteCaller(ctx context.Context, c *gin.Context, agent string) context.Context {
	scope := browserScope(c)
	if scope == "" {
		return rt.withRemoteCaller(ctx, RequestAuthToken(c), agent)
	}
	ctx = rt.withRemoteCaller(appremote.WithBrowserScope(ctx, scope), RequestAuthToken(c), agent)
	// 对话内开通本人编辑权限，与目录管理入口使用相同的 Cookie 登录和同源检查。
	if checkBrowserOwnerOrigin(c.Request) == nil {
		ctx = appremote.WithBrowserEditOwner(ctx, rt.WorkspaceJobs)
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
