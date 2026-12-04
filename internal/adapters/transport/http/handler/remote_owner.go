package handler

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fkteams/internal/adapters/transport/http/origin"
	"net/http"
	"strconv"
	"time"

	appremote "fkteams/internal/app/remote"
	"fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
	"github.com/gin-gonic/gin"
)

func checkBrowserOwnerOrigin(r *http.Request) error {
	var protection http.CrossOriginProtection
	return protection.Check(r)
}

// RequireRemoteOwner 接受单用户 Web 登录会话；通过 Bearer 调用的客户端还需提供实例凭据。
func (rt *Runtime) RequireRemoteOwner(c *gin.Context) {
	chain := rt.remotePrincipal(c)
	if chain == nil {
		c.Abort()
		return
	}
	if c.GetHeader("Authorization") == "" {
		if err := checkBrowserOwnerOrigin(c.Request); err != nil {
			Fail(c, http.StatusForbidden, "请在当前实例页面中修改远程配置")
			c.Abort()
			return
		}
	} else {
		token := c.GetHeader("X-Fkteams-Remote-Owner")
		digest := sha256.Sum256([]byte(token))
		if token == "" || subtle.ConstantTimeCompare(digest[:], rt.RemoteOwnerDigest[:]) != 1 {
			Fail(c, http.StatusForbidden, "管理 API 需要本次服务启动后生成的实例凭据")
			c.Abort()
			return
		}
	}
	c.Request = c.Request.WithContext(port.WithAdminAuditActor(c.Request.Context(), chain[0]))
	c.Next()
}

// RegisterRemoteOwnerRoutes 接入实例所有者可用的目录用例。
func (rt *Runtime) RegisterRemoteOwnerRoutes(routes *gin.RouterGroup) {
	routes.Use(rt.RequireRemoteOwner)
	rt.registerTerminalRoutes(routes)
	routes.GET("/connected-hosts", func(c *gin.Context) { OK(c, rt.RemoteCatalog.ConnectedHosts(browserScope(c))) })
	routes.GET("/hosts/:id/host-key", func(c *gin.Context) {
		if rt.ManualProbe == nil {
			Fail(c, 503, "连接服务不可用")
			return
		}
		release, ok := rt.beginTask()
		if !ok {
			Fail(c, 503, "服务正在关闭")
			return
		}
		defer release()
		ctx, cancel := rt.newTaskContext(c.Request.Context())
		defer cancel()
		pin, err := rt.ManualProbe.HostFingerprint(ctx, c.Param("id"), c.Query("algorithm"))
		if err != nil {
			Fail(c, 422, "无法获取主机指纹，请检查服务器地址、连通性和算法")
			return
		}
		OK(c, gin.H{"fingerprint": pin})
	})
	routes.GET("/hosts/:id/directory", rt.RemoteDirectoryHandler())
	routes.GET("/hosts/:id/file", rt.RemoteFileHandler())
	routes.POST("/hosts/:id/password-login", rt.passwordLogin)
	routes.DELETE("/hosts/:id/saved-login", func(c *gin.Context) {
		if rt.ManualProbe == nil {
			Fail(c, 503, "连接服务不可用")
			return
		}
		if err := rt.ManualProbe.ForgetBrowserLogin(c.Request.Context(), c.Param("id")); err != nil {
			Fail(c, 503, "移除已保存登录失败")
			return
		}
		OK(c, nil)
	})
	routes.POST("/hosts/:id/disconnect", func(c *gin.Context) {
		rt.RemoteCatalog.DisconnectBrowser(browserScope(c), c.Param("id"))
		OK(c, nil)
	})
	routes.POST("/probe-session/close", func(c *gin.Context) {
		scope, ok := probeSessionScope(c)
		if !ok || scope == "" {
			Fail(c, 400, "无效的实连会话")
			return
		}
		if rt.ManualProbe != nil {
			rt.ManualProbe.ReleaseSession(scope)
		}
		OK(c, nil)
	})
	routes.GET("/hosts/:id/terminal", func(c *gin.Context) {
		snapshot, err := rt.RemoteCatalog.HostCommandActivity(appremote.WithBrowserScope(c.Request.Context(), browserScope(c)), c.Param("id"), c.Query("after"))
		if err != nil {
			remoteDirectoryError(c, err, "无法读取主机命令输出")
			return
		}
		OK(c, snapshot)
	})
	routes.GET("/workspaces/:id/terminal", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		entries, err := rt.RemoteCatalog.BrowserCommandActivity(c.Request.Context(), browserScope(c), c.Param("id"), c.Query("after"))
		switch {
		case errors.Is(err, appremote.ErrConnectFirst):
			Fail(c, http.StatusPreconditionRequired, "请在当前浏览器连接目标服务器")
		case errors.Is(err, port.ErrDenied):
			Fail(c, http.StatusForbidden, "当前浏览器没有该工作空间的终端访问权")
		case err != nil:
			Fail(c, http.StatusInternalServerError, "无法获取命令输出")
		default:
			OK(c, entries)
		}
	})
	routes.GET("/catalog", func(c *gin.Context) {
		data, err := rt.RemoteCatalog.OwnerInventory(c.Request.Context())
		if err != nil {
			Fail(c, 500, "读取管理目录失败")
			return
		}
		OK(c, struct {
			remote.OwnerInventory
			CurrentUser    string   `json:"current_user"`
			ConnectedHosts []string `json:"connected_hosts"`
		}{data, port.AdminAuditActor(c.Request.Context()).ID, rt.RemoteCatalog.ConnectedHosts(browserScope(c))})
	})
	routes.GET("/audit", func(c *gin.Context) {
		cursor, err := strconv.ParseInt(c.DefaultQuery("before", "0"), 10, 64)
		if err != nil || cursor < 0 {
			Fail(c, 400, "无效的审计游标")
			return
		}
		data, err := rt.RemoteCatalog.AuditBefore(c.Request.Context(), cursor)
		if err != nil {
			Fail(c, 500, "读取审计失败")
			return
		}
		OK(c, data)
	})
	routes.PUT("/routes/:id", ownerMutation(func(ctx context.Context, id string, r remote.Route) error {
		r.ID = id
		return rt.RemoteCatalog.SaveRoute(ctx, r)
	}))
	routes.POST("/routes/:id/remove", ownerMutation(func(ctx context.Context, id string, req struct {
		Revision string `json:"revision"`
	}) error {
		return rt.RemoteCatalog.DeleteRoute(ctx, id, req.Revision)
	}))
	routes.POST("/route-probe", rt.probeRoute)
	routes.POST("/route-review", func(c *gin.Context) {
		var input struct {
			Nodes    []string `json:"nodes"`
			MaxJumps *int     `json:"max_jumps"`
		}
		if err := c.ShouldBindJSON(&input); err != nil || input.MaxJumps == nil {
			Fail(c, 400, "请输入有序节点和跳板数上限")
			return
		}
		result, err := rt.RemoteCatalog.ReviewRoute(c.Request.Context(), input.Nodes, *input.MaxJumps)
		if errors.Is(err, appremote.ErrRouteInput) {
			Fail(c, 400, "节点或跳板数上限无效")
			return
		}
		if err != nil {
			Fail(c, 500, "读取路线配置失败")
			return
		}
		OK(c, result)
	})
	type credentialChange struct {
		ID          string `json:"id"`
		Fingerprint string `json:"fingerprint"`
		Version     int64  `json:"version"`
	}
	routes.POST("/credentials", ownerMutation(func(ctx context.Context, _ string, p credentialChange) error {
		return rt.RemoteCatalog.CreateAgentCredential(ctx, p.ID, p.Fingerprint)
	}))
	routes.PUT("/credentials/:id", ownerMutation(func(ctx context.Context, id string, p credentialChange) error {
		return rt.RemoteCatalog.RotateAgentCredential(ctx, id, p.Fingerprint, p.Version)
	}))
	routes.GET("/credentials/:id/status", func(c *gin.Context) {
		status, err := rt.RemoteCatalog.InspectAgentCredential(c.Request.Context(), c.Param("id"))
		if errors.Is(err, port.ErrDenied) {
			Fail(c, 409, "凭证已撤销或版本已变更，请刷新目录")
			return
		}
		if err != nil {
			Fail(c, 503, "无法检查本机 SSH Agent，请确认凭证和服务端 Agent 可用")
			return
		}
		OK(c, status)
	})
	routes.POST("/credentials/:id/revoke", ownerMutation(func(ctx context.Context, id string, p credentialChange) error {
		return rt.RemoteCatalog.RevokeAgentCredential(ctx, id, p.Version)
	}))
	routes.POST("/hosts", ownerMutation(func(ctx context.Context, _ string, h remote.Host) error { return rt.RemoteCatalog.CreateHost(ctx, h) }))
	routes.PUT("/hosts/:id", ownerMutation(func(ctx context.Context, id string, req struct {
		Address  string `json:"address"`
		Previous string `json:"previous_address"`
	}) error {
		return rt.RemoteCatalog.UpdateHostAddress(ctx, id, req.Previous, req.Address)
	}))
	routes.PUT("/hosts/:id/profile", ownerMutation(func(ctx context.Context, id string, p remote.ReadProfile) error {
		return rt.RemoteCatalog.SetReadProfile(ctx, id, p)
	}))
	routes.PUT("/job-policy", ownerMutation(func(ctx context.Context, _ string, p remote.JobPolicy) error {
		if rt.WorkspaceJobs == nil {
			return errors.New("workspace jobs unavailable")
		}
		return rt.WorkspaceJobs.SetJobPolicy(ctx, p)
	}))
	routes.POST("/workspaces/:id/root", rt.createRemoteWorkspaceRoot)
	routes.POST("/workspaces", func(c *gin.Context) {
		var w remote.Workspace
		if err := c.ShouldBindJSON(&w); err != nil {
			Fail(c, 400, "工作空间参数无效")
			return
		}
		ctx := c.Request.Context()
		if c.GetHeader("Authorization") != "" {
			ownerResult(c, rt.RemoteCatalog.CreateWorkspace(ctx, w))
			return
		}
		ownerResult(c, rt.RemoteCatalog.CreatePersonalWorkspace(ctx, w, port.AdminAuditActor(ctx)))
	})
	routes.PUT("/workspaces/:id/grants", ownerMutation(func(ctx context.Context, id string, req struct {
		Subject remote.Principal `json:"subject"`
		Allow   *bool            `json:"allow"`
	}) error {
		if req.Allow == nil {
			return appremote.ErrInvalidGrant
		}
		return rt.RemoteCatalog.SetReadGrant(ctx, id, req.Subject, *req.Allow)
	}))
	routes.PUT("/workspaces/:id/edit-grants", ownerMutation(func(ctx context.Context, id string, req struct {
		User  string `json:"user"`
		Allow *bool  `json:"allow"`
	}) error {
		if req.Allow == nil {
			return appremote.ErrInvalidGrant
		}
		return rt.RemoteCatalog.SetEditGrant(ctx, id, req.User, *req.Allow)
	}))
	routes.POST("/hosts/:id/remove", func(c *gin.Context) {
		var req struct {
			Address    string             `json:"address" binding:"required"`
			Workspaces []remote.Workspace `json:"workspaces" binding:"required"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			Fail(c, 400, "请确认要删除的连接及工作空间")
			return
		}
		if err := rt.RemoteCatalog.RemoveConnection(c.Request.Context(), remote.Host{ID: c.Param("id"), Address: req.Address}, req.Workspaces); err != nil {
			Fail(c, 409, "连接或关联配置已变更，请刷新连接列表后重新确认")
			return
		}
		OK(c, nil)
	})
	routes.DELETE("/hosts/:id", ownerAction(func(ctx context.Context, id string) error { return rt.RemoteCatalog.DeleteHost(ctx, id) }))
	routes.DELETE("/workspaces/:id", ownerAction(func(ctx context.Context, id string) error { return rt.RemoteCatalog.DeleteWorkspace(ctx, id) }))
	routes.POST("/managers", ownerMutation(func(ctx context.Context, _ string, p struct {
		Username string `json:"username"`
	}) error {
		return rt.RemoteCatalog.SetManager(ctx, p.Username, true)
	}))
	// 主体 ID 可以包含斜线，撤销管理权限时也从 JSON 接收用户名。
	routes.POST("/managers/revoke", ownerMutation(func(ctx context.Context, _ string, p struct {
		Username string `json:"username"`
	}) error {
		return rt.RemoteCatalog.SetManager(ctx, p.Username, false)
	}))
	routes.POST("/keys", func(c *gin.Context) {
		var req struct {
			ID      string           `json:"id"`
			Subject remote.Principal `json:"subject"`
			TTL     string           `json:"ttl"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			Fail(c, 400, "凭据参数无效")
			return
		}
		ttl, err := time.ParseDuration(req.TTL)
		if err != nil || ttl < time.Second {
			Fail(c, 400, "有效期至少为 1 秒，例如 24h")
			return
		}
		token, err := rt.RemoteCatalog.IssueReadKey(c.Request.Context(), req.ID, req.Subject, ttl)
		if err != nil {
			Fail(c, 409, "签发失败，请检查凭据 ID 是否唯一、主体是否有效")
			return
		}
		OK(c, gin.H{"token": token})
	})
	routes.DELETE("/keys/:id", ownerAction(func(ctx context.Context, id string) error { return rt.RemoteCatalog.RevokeReadKey(ctx, id) }))
}

func ownerMutation[T any](apply func(context.Context, string, T) error) gin.HandlerFunc {
	return func(c *gin.Context) {
		var input T
		if err := c.ShouldBindJSON(&input); err != nil {
			Fail(c, 400, "请求内容无效")
			return
		}
		ownerResult(c, apply(c.Request.Context(), c.Param("id"), input))
	}
}

func ownerAction(apply func(context.Context, string) error) gin.HandlerFunc {
	return func(c *gin.Context) { ownerResult(c, apply(c.Request.Context(), c.Param("id"))) }
}

func ownerResult(c *gin.Context, err error) {
	if err != nil {
		Fail(c, 409, "操作未保存，请检查输入、资源 ID 和关联的工作空间")
		return
	}
	OK(c, nil)
}

// 以已验证的登录凭据和本次页面解锁生成的随机值共同隔离前缀。
func probeSessionScope(c *gin.Context) (string, bool) {
	nonce := c.GetHeader("X-Fkteams-Probe-Session")
	if nonce == "" {
		return "", true
	}
	if len(nonce) != 32 {
		return "", false
	}
	if _, err := hex.DecodeString(nonce); err != nil {
		return "", false
	}
	digest := sha256.Sum256([]byte(RequestAuthToken(c) + "\x00" + nonce))
	return hex.EncodeToString(digest[:]), true
}

const browserCookieName = "fk_remote_session"

func browserScope(c *gin.Context) string {
	nonce, _ := c.Cookie(browserCookieName)
	return scopeForNonce(c, nonce)
}

func scopeForNonce(c *gin.Context, nonce string) string {
	token, err := c.Cookie(authCookieName)
	if c.GetHeader("Authorization") != "" || err != nil || token == "" || len(nonce) != 32 {
		return ""
	}
	digest := sha256.Sum256([]byte(token + "\x00" + nonce))
	return hex.EncodeToString(digest[:])
}

func newBrowserNonce() string {
	var b [16]byte
	rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func setBrowserCookie(c *gin.Context, value string, age int) {
	http.SetCookie(c.Writer, &http.Cookie{Name: browserCookieName, Value: value, Path: "/api/fkteams", HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: requestUsesHTTPS(c.Request), MaxAge: age})
}

// RemoteLogoutHandler 退出登录时一并释放该浏览器在服务端的 SSH 连接。
func (rt *Runtime) RemoteLogoutHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		if scope := browserScope(c); scope != "" && rt.RemoteCatalog != nil {
			rt.RemoteCatalog.DisconnectBrowser(scope, "")
		}
		LogoutHandler()(c)
	}
}

func (rt *Runtime) passwordLogin(c *gin.Context) {
	if !origin.AllowsCredentialInput(c.Request) {
		Fail(c, 400, "请通过 HTTPS 或本机回环地址打开页面后再输入 SSH 密码")
		return
	}
	var input struct {
		Username     string `json:"username"`
		Password     []byte `json:"password"`
		ConnectFiles bool   `json:"connect_files"`
		Remember     bool   `json:"remember"`
		Mode         string `json:"mode"`
		HostKey      string `json:"host_key"`
	}
	defer func() { clear(input.Password) }()
	if err := c.ShouldBindJSON(&input); err != nil {
		Fail(c, 400, "密码登录参数无效")
		return
	}
	if rt.ManualProbe == nil {
		Fail(c, 503, "实连验证服务不可用")
		return
	}
	release, ok := rt.beginTask()
	if !ok {
		Fail(c, 503, "服务正在关闭")
		return
	}
	defer release()
	ctx, cancel := rt.newTaskContext(c.Request.Context())
	defer cancel()
	var result remote.ProbeResult
	var err error
	if !input.ConnectFiles && (input.Remember || input.Mode != "") {
		Fail(c, 400, "请选择交互连接以保存或复用登录")
		return
	}
	if input.ConnectFiles {
		nonce, _ := c.Cookie(browserCookieName)
		fresh := len(nonce) != 32
		if fresh {
			nonce = newBrowserNonce()
		}
		scope := scopeForNonce(c, nonce)
		if scope == "" {
			Fail(c, 403, "请在登录后的页面中连接服务器")
			return
		}
		switch input.Mode {
		case "saved", "agent":
			if input.Remember || len(input.Password) != 0 || input.Username != "" || input.HostKey != "" {
				Fail(c, 400, "连接参数不匹配")
				return
			}
			if input.Mode == "saved" {
				result, err = rt.ManualProbe.ConnectSavedBrowser(ctx, scope, c.Param("id"))
			} else {
				result, err = rt.ManualProbe.ConnectAgentBrowser(ctx, scope, c.Param("id"))
			}
		case "":
			if input.Remember {
				result, err = rt.ManualProbe.ConnectAndRemember(ctx, scope, c.Param("id"), input.Username, input.HostKey, input.Password)
			} else {
				result, err = rt.ManualProbe.ConnectBrowser(ctx, scope, c.Param("id"), input.Username, input.HostKey, input.Password)
			}
		default:
			Fail(c, 400, "未知的登录方式")
			return
		}
		if err == nil && fresh && len(result.Targets) == 1 && result.Targets[0].Status == "verified" {
			setBrowserCookie(c, nonce, 0)
		}
	} else {
		result, err = rt.ManualProbe.VerifyPassword(ctx, c.Param("id"), input.Username, input.HostKey, input.Password)
	}
	if errors.Is(err, appremote.ErrBrowserRoute) {
		Fail(c, 409, "此主机已绑定跳板路线，请在 SSH 密钥设置中配置路线的登录身份")
		return
	}
	if errors.Is(err, appremote.ErrRouteInput) {
		Fail(c, 400, "请检查已登记的主机、用户名、密码长度和主机指纹")
		return
	}
	writeProbeResult(c, result, err)
}

func (rt *Runtime) probeRoute(c *gin.Context) {
	var input struct {
		Route    string   `json:"route"`
		Revision string   `json:"revision"`
		Prefix   []string `json:"prefix"`
		Targets  []string `json:"targets"`
		Limit    *int     `json:"max_jumps"`
		Key      []byte   `json:"vault_key"`
	}
	if err := c.ShouldBindJSON(&input); err != nil || (input.Route == "" && input.Limit == nil) || (input.Route != "" && (input.Limit != nil || input.Prefix != nil)) {
		Fail(c, 400, "请输入跳板及目标")
		return
	}
	if rt.ManualProbe == nil {
		Fail(c, 503, "实连验证服务不可用")
		return
	}
	defer clear(input.Key)
	if len(input.Key) > 0 && !origin.AllowsCredentialInput(c.Request) {
		Fail(c, 400, "托管凭证需要 HTTPS 或本机回环访问")
		return
	}
	release, ok := rt.beginTask()
	if !ok {
		Fail(c, 503, "服务正在关闭")
		return
	}
	defer release()
	ctx, cancel := rt.newTaskContext(c.Request.Context())
	defer cancel()
	scope, ok := probeSessionScope(c)
	if !ok {
		Fail(c, 400, "无效的实连会话")
		return
	}
	var result remote.ProbeResult
	var err error
	if input.Route != "" {
		result, err = rt.ManualProbe.VerifyRoute(ctx, scope, input.Route, input.Revision, input.Targets, input.Key)
	} else {
		result, err = rt.ManualProbe.VerifySession(ctx, scope, input.Prefix, input.Targets, *input.Limit, input.Key)
	}
	writeProbeResult(c, result, err)
}

func writeProbeResult(c *gin.Context, result remote.ProbeResult, err error) {
	switch {
	case errors.Is(err, appremote.ErrRouteInput):
		Fail(c, 400, "请检查重复节点、跳数、主机指纹和登录身份")
	case errors.Is(err, appremote.ErrVaultKey):
		Fail(c, 422, "请选择与托管凭证匹配的解锁文件")
	case errors.Is(err, appremote.ErrReadCapacity):
		Fail(c, 409, "已有实连验证正在进行")
	case errors.Is(err, port.ErrDenied):
		Fail(c, 409, "验证期间配置已变更")
	case err != nil:
		Fail(c, 503, "实连验证中断")
	default:
		OK(c, result)
	}
}

// RegisterRemoteVaultRoutes 接入管理员的托管凭证写入与撤销操作。
func (rt *Runtime) RegisterRemoteVaultRoutes(routes *gin.RouterGroup) {
	routes.Use(rt.RequireRemoteOwner)
	routes.Use(func(c *gin.Context) {
		if rt.ManualProbe == nil {
			Fail(c, 503, "实连服务不可用")
			c.Abort()
			return
		}
		c.Next()
	})
	routes.PUT("/:id", func(c *gin.Context) {
		if !origin.AllowsCredentialInput(c.Request) {
			Fail(c, 400, "托管凭证需要 HTTPS 或本机回环访问")
			return
		}
		var input struct {
			remote.VaultProfile
			Key        []byte `json:"vault_key"`
			Secret     []byte `json:"secret"`
			Passphrase []byte `json:"passphrase"`
		}
		defer func() { clear(input.Key); clear(input.Secret); clear(input.Passphrase) }()
		if err := c.ShouldBindJSON(&input); err != nil {
			Fail(c, 400, "凭证输入无效")
			return
		}
		input.HostID = c.Param("id")
		err := rt.ManualProbe.SaveLogin(c.Request.Context(), input.VaultProfile, port.ProbeLogin{Kind: input.Kind, Secret: input.Secret, Passphrase: input.Passphrase}, input.Key)
		if err != nil {
			Fail(c, 409, "保存失败，请核对解锁文件、主机指纹、凭证内容及当前版本")
			return
		}
		OK(c, nil)
	})
	routes.POST("/:id/remove", ownerMutation(func(ctx context.Context, id string, input struct {
		Revision string `json:"revision"`
	}) error {
		return rt.ManualProbe.RemoveLogin(ctx, id, input.Revision)
	}))
}
