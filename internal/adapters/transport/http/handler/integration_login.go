package handler

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"time"

	"fkteams/internal/app/config"
	"fkteams/internal/app/integration"
	"github.com/gin-gonic/gin"
)

// IntegrationLoginRoutes 接入仅供已认证浏览器用户使用的供应商与通道登录用例。
func (rt *Runtime) IntegrationLoginRoutes(routes *gin.RouterGroup) {
	routes.Use(func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		auth := config.Get().Server.Auth
		if !auth.Enabled || auth.Validate() != nil || !validateAuthToken(RequestAuthToken(c), auth) {
			Fail(c, 401, "请先启用 Web 认证并登录")
			c.Abort()
			return
		}
		c.Next()
	})
	routes.GET("/weixin", func(c *gin.Context) {
		if rt.WeixinLogin == nil {
			OK(c, integration.LoginStatus{State: "inactive"})
			return
		}
		OK(c, rt.WeixinLogin.Status())
	})
	routes.GET("/copilot", rt.copilotLogin("status"))
	routes.POST("/copilot/start", rt.copilotLogin("start"))
	routes.POST("/copilot/check", rt.copilotLogin("check"))
	routes.DELETE("/copilot", rt.copilotLogin("logout"))
}

func (rt *Runtime) copilotLogin(action string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if rt.CopilotLogin == nil {
			Fail(c, 503, "Copilot 登录服务不可用")
			return
		}
		token := RequestAuthToken(c)
		digest := sha256.Sum256([]byte(token))
		session := hex.EncodeToString(digest[:])
		ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Second)
		defer cancel()
		var s integration.LoginStatus
		var err error
		switch action {
		case "start":
			s, err = rt.CopilotLogin.Start(ctx, session)
		case "check":
			s, err = rt.CopilotLogin.Check(ctx, session, func() bool { return config.Get().Server.Auth.Enabled && ValidateToken(token) })
		case "logout":
			err = rt.CopilotLogin.Logout()
			s.State = "inactive"
		default:
			s = rt.CopilotLogin.Status(session)
		}
		if errors.Is(err, config.ErrExecutionsActive) {
			Fail(c, http.StatusConflict, "请等待运行中的任务结束后重试")
			return
		}
		if err != nil {
			Fail(c, http.StatusBadGateway, "供应商授权未完成，请重试")
			return
		}
		OK(c, s)
	}
}
