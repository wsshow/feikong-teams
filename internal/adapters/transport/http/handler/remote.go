package handler

import (
	"fkteams/internal/app/config"
	"fkteams/internal/domain/remote"
	"github.com/gin-gonic/gin"
	"net/http"
)

// RemoteWorkspacesHandler 返回已登录用户获准访问的工作空间。
func (rt *Runtime) RemoteWorkspacesHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		auth := config.Get().Server.Auth
		if !auth.Enabled || auth.Validate() != nil || !validateAuthToken(RequestAuthToken(c), auth) {
			Fail(c, http.StatusUnauthorized, "需要登录后查看远程工作空间")
			return
		}
		if rt.RemoteCatalog == nil {
			Fail(c, http.StatusServiceUnavailable, "远程资源目录不可用")
			return
		}
		spaces, err := rt.RemoteCatalog.Visible(c.Request.Context(), []remote.Principal{{Kind: "user", ID: auth.Username}})
		if err != nil {
			Fail(c, http.StatusInternalServerError, "读取远程工作空间失败")
			return
		}
		OK(c, spaces)
	}
}
