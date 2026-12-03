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
	auth := config.Get().Server.Auth
	if !auth.Enabled || auth.Validate() != nil || !validateAuthToken(RequestAuthToken(c), auth) {
		Fail(c, http.StatusUnauthorized, "需要登录后查看远程工作空间")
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
		name := c.Query("path")
		data, err := rt.RemoteCatalog.ReadFile(c.Request.Context(), chain, c.Param("workspaceID"), name)
		if err != nil {
			switch {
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
