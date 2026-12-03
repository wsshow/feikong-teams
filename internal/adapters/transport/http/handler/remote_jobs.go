package handler

import (
	"errors"
	"strconv"

	app "fkteams/internal/app/remote"
	d "fkteams/internal/domain/remote"
	port "fkteams/internal/ports/remote"
	"github.com/gin-gonic/gin"
)

// RegisterWorkspaceJobRoutes 将核验作业绑定到已认证的 Web 用户。
func (rt *Runtime) RegisterWorkspaceJobRoutes(routes *gin.RouterGroup) {
	dispatch := func(f func(*gin.Context, d.Principal) (any, error)) gin.HandlerFunc {
		return func(c *gin.Context) {
			if _, err := c.Cookie(authCookieName); err != nil || c.GetHeader("Authorization") != "" {
				Fail(c, 403, "请通过 Web 登录后访问作业")
				return
			}
			p := rt.remotePrincipal(c)
			if p == nil {
				return
			}
			if rt.WorkspaceJobs == nil {
				Fail(c, 503, "作业服务不可用")
				return
			}
			v, err := f(c, p[0])
			switch {
			case err == nil:
				OK(c, v)
			case errors.Is(err, port.ErrDenied):
				Fail(c, 403, "作业或工作空间不可访问")
			case errors.Is(err, port.ErrJobConflict):
				Fail(c, 409, "同一请求键已用于其他作业")
			case errors.Is(err, port.ErrJobCapacity):
				Fail(c, 429, "待处理作业已达配额")
			case errors.Is(err, app.ErrInvalidText):
				Fail(c, 400, "作业参数无效")
			default:
				Fail(c, 500, "无法保存或读取作业")
			}
		}
	}
	routes.GET("/events", dispatch(func(c *gin.Context, p d.Principal) (any, error) {
		return rt.WorkspaceJobs.Inbox(c.Request.Context(), p)
	}))
	routes.POST("/events/:id/ack", dispatch(func(c *gin.Context, p d.Principal) (any, error) {
		return nil, rt.WorkspaceJobs.Acknowledge(c.Request.Context(), p, c.Param("id"))
	}))
	routes.GET("", dispatch(func(c *gin.Context, p d.Principal) (any, error) { return rt.WorkspaceJobs.List(c.Request.Context(), p) }))
	routes.POST("", dispatch(func(c *gin.Context, p d.Principal) (any, error) {
		var req struct {
			Key string `json:"key"`
			d.CheckSpec
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			return nil, app.ErrInvalidText
		}
		return rt.WorkspaceJobs.Submit(c.Request.Context(), p, req.Key, req.CheckSpec)
	}))
	routes.POST("/batch", dispatch(func(c *gin.Context, p d.Principal) (any, error) {
		var req struct {
			Key string `json:"key"`
			d.BatchSpec
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			return nil, app.ErrInvalidText
		}
		id, err := rt.WorkspaceJobs.SubmitBatch(c.Request.Context(), p, req.Key, req.BatchSpec)
		return gin.H{"id": id}, err
	}))
	routes.GET("/:id/history", dispatch(func(c *gin.Context, p d.Principal) (any, error) {
		after, err := strconv.ParseInt(c.DefaultQuery("after", "0"), 10, 64)
		if err != nil {
			return nil, app.ErrInvalidText
		}
		return rt.WorkspaceJobs.History(c.Request.Context(), p, c.Param("id"), after)
	}))
	routes.POST("/:id/cancel", dispatch(func(c *gin.Context, p d.Principal) (any, error) {
		return nil, rt.WorkspaceJobs.Cancel(c.Request.Context(), p, c.Param("id"))
	}))
}
