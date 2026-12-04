package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"fkteams/internal/adapters/transport/http/origin"
	"fkteams/internal/app/chat/taskstream"
	"fkteams/internal/app/config"
	appremote "fkteams/internal/app/remote"
	port "fkteams/internal/ports/remote"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

// TerminalFollowUpHandler 只向当前浏览器控制的终端任务追加后续消息。
func (rt *Runtime) TerminalFollowUpHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		var body struct {
			Task    string `json:"session_id"`
			Control string `json:"control"`
			Message string `json:"message"`
		}
		if c.ShouldBindJSON(&body) != nil || !validateSessionID(body.Task) || body.Control == "" || strings.TrimSpace(body.Message) == "" {
			Fail(c, http.StatusBadRequest, "invalid terminal follow-up")
			return
		}
		t, err := rt.RemoteCatalog.BrowserTerminal(terminalContext(c), c.Param("id"), c.Param("terminal"), true)
		if err != nil {
			remoteDirectoryError(c, err, "无法访问原终端")
			return
		}
		info := t.Info()
		if info.Ended || info.Task != body.Task || info.Control != body.Control {
			Fail(c, http.StatusConflict, "终端任务已变更，请重新发送")
			return
		}
		stream := rt.streamForQueueRequest(c, body.Task)
		if stream == nil {
			return
		}
		if stream.TerminalID() != info.ID {
			Fail(c, http.StatusConflict, "终端任务已变更，请重新发送")
			return
		}
		message := queuedChatMessage(taskstream.QueueFollowUp, body.Message, nil)
		message.TerminalID = info.ID
		queued, err := rt.Queues.Enqueue(stream, message)
		if err != nil {
			writeTaskQueueError(c, err)
			return
		}
		writeStreamQueuedResponse(c, body.Task, stream, queued)
	}
}

func terminalContext(c *gin.Context) context.Context {
	return appremote.WithBrowserScope(c.Request.Context(), browserScope(c))
}

func (rt *Runtime) registerTerminalRoutes(routes *gin.RouterGroup) {
	routes.GET("/terminals", func(c *gin.Context) { OK(c, rt.RemoteCatalog.Terminals(terminalContext(c))) })
	group := routes.Group("/hosts/:id/terminals")
	group.POST("", func(c *gin.Context) {
		release, ok := rt.beginTask()
		if !ok {
			Fail(c, 503, "服务正在关闭")
			return
		}
		ctx, cancel := rt.newTaskContext(terminalContext(c))
		openCtx, stopOpen := context.WithTimeout(ctx, 15*time.Second)
		t, err := rt.RemoteCatalog.OpenTerminal(openCtx, c.Param("id"))
		stopOpen()
		cancel()
		if err != nil {
			release()
			if errors.Is(err, appremote.ErrReadCapacity) {
				Fail(c, 409, "此服务器的终端已达上限，请结束一个会话")
				return
			}
			if errors.Is(err, port.ErrDenied) || errors.Is(err, appremote.ErrConnectFirst) {
				remoteDirectoryError(c, err, "请先登录目标服务器")
				return
			}
			Fail(c, 502, "无法打开交互式 Shell，请检查服务器是否支持 PTY")
			return
		}
		go func() {
			defer release()
			stop := context.AfterFunc(rt.taskContext, t.Close)
			defer stop()
			t.Wait()
		}()
		OK(c, t.Info())
	})
	group.GET("/:terminal", func(c *gin.Context) {
		t, err := rt.RemoteCatalog.BrowserTerminal(terminalContext(c), c.Param("id"), c.Param("terminal"), false)
		if err != nil {
			remoteDirectoryError(c, err, "终端已结束，请新建终端")
			return
		}
		OK(c, t.Info())
	})
	group.PUT("/:terminal", func(c *gin.Context) {
		t, err := rt.RemoteCatalog.BrowserTerminal(terminalContext(c), c.Param("id"), c.Param("terminal"), true)
		if err != nil {
			remoteDirectoryError(c, err, "无法重命名终端")
			return
		}
		var body struct {
			Name string `json:"name"`
		}
		if c.ShouldBindJSON(&body) != nil || t.Rename(body.Name) != nil {
			Fail(c, 400, "请输入 1 至 32 个字符的终端名称")
			return
		}
		OK(c, t.Info())
	})
	group.PUT("/:terminal/control", func(c *gin.Context) {
		t, err := rt.RemoteCatalog.BrowserTerminal(terminalContext(c), c.Param("id"), c.Param("terminal"), true)
		if err != nil {
			remoteDirectoryError(c, err, "无法切换终端控制权")
			return
		}
		var body struct {
			Assistant *bool  `json:"assistant"`
			Control   string `json:"control"`
		}
		if c.ShouldBindJSON(&body) != nil || body.Assistant == nil {
			Fail(c, 400, "请选择终端控制方式")
			return
		}
		if err := t.SetAssistantControl(*body.Assistant, body.Control); err != nil {
			if errors.Is(err, port.ErrTerminalBusy) {
				Fail(c, 409, "接管需要 Bash 4.4 或更高版本，请先回到空提示符")
			} else {
				Fail(c, 409, "终端控制权已变更")
			}
			return
		}
		OK(c, t.Info())
	})
	group.POST("/:terminal/proposals/:proposal", func(c *gin.Context) {
		t, err := rt.RemoteCatalog.BrowserTerminal(terminalContext(c), c.Param("id"), c.Param("terminal"), true)
		if err != nil {
			remoteDirectoryError(c, err, "无法访问原终端")
			return
		}
		var body struct {
			Execute *bool `json:"execute"`
		}
		if c.ShouldBindJSON(&body) != nil || body.Execute == nil {
			Fail(c, 400, "请选择执行或拒绝")
			return
		}
		if err := t.DecideCommand(c.Param("proposal"), *body.Execute); err != nil {
			Fail(c, 409, "命令已处理或控制权已变更")
			return
		}
		OK(c, nil)
	})
	group.DELETE("/:terminal", func(c *gin.Context) {
		if err := rt.RemoteCatalog.RemoveTerminal(terminalContext(c), c.Param("id"), c.Param("terminal")); err != nil {
			remoteDirectoryError(c, err, "无法关闭终端")
			return
		}
		OK(c, nil)
	})
	group.GET("/:terminal/socket", rt.terminalSocket)
}

func (rt *Runtime) terminalSocket(c *gin.Context) {
	if !origin.IsSameOrigin(c.Request) {
		Fail(c, 403, "请从当前实例打开终端")
		return
	}
	offset, err := strconv.ParseInt(c.DefaultQuery("after", "0"), 10, 64)
	if err != nil || offset < 0 {
		Fail(c, 400, "无效的终端游标")
		return
	}
	release, ok := rt.beginTask()
	if !ok {
		Fail(c, 503, "服务正在关闭")
		return
	}
	defer release()
	ctx, cancel := rt.newTaskContext(terminalContext(c))
	defer cancel()
	host, id, token := c.Param("id"), c.Param("terminal"), RequestAuthToken(c)
	terminal, err := rt.RemoteCatalog.BrowserTerminal(ctx, host, id, true)
	if err != nil {
		remoteDirectoryError(c, err, "终端已结束，请新建终端")
		return
	}
	ws, err := upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	stop := context.AfterFunc(ctx, func() { _ = ws.Close() })
	defer stop()
	ws.SetReadLimit(64 << 10)
	valid := func(touch bool) bool {
		auth := config.Get().Server.Auth
		if ctx.Err() != nil || !auth.Enabled || auth.Validate() != nil || !validateAuthToken(token, auth) {
			return false
		}
		current, err := rt.RemoteCatalog.BrowserTerminal(ctx, host, id, touch)
		return err == nil && current == terminal
	}
	// 保持仍有浏览器观察的 SSH 租约，失去心跳的浏览器只脱离本次订阅。
	const pongWait = 50 * time.Second
	_ = ws.SetReadDeadline(time.Now().Add(pongWait))
	ws.SetPongHandler(func(string) error {
		if !valid(true) {
			return port.ErrDenied
		}
		return ws.SetReadDeadline(time.Now().Add(pongWait))
	})
	// 单一读取者独立接收输入，输出始终由当前处理协程顺序发送。
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		defer cancel()
		for {
			kind, data, err := ws.ReadMessage()
			if err != nil || !valid(true) {
				return
			}
			switch kind {
			case websocket.BinaryMessage:
				if err := terminal.Send(data); err != nil && !errors.Is(err, port.ErrDenied) {
					return
				}
			case websocket.TextMessage:
				var size struct {
					Cols int `json:"cols"`
					Rows int `json:"rows"`
				}
				if json.Unmarshal(data, &size) != nil || terminal.Resize(size.Cols, size.Rows) != nil {
					return
				}
			}
		}
	}()
	defer func() { cancel(); _ = ws.Close(); <-readerDone }()
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	var previous appremote.TerminalInfo
	for valid(false) {
		info, start, data, changed := terminal.ReadAfter(offset)
		_ = ws.SetWriteDeadline(time.Now().Add(webSocketWriteTimeout))
		if previous != info || start != offset {
			if ws.WriteJSON(gin.H{"terminal": info, "offset": start, "gap": start != offset}) != nil {
				return
			}
			previous = info
		}
		if len(data) > 0 && ws.WriteMessage(websocket.BinaryMessage, data) != nil {
			return
		}
		offset = start + int64(len(data))
		if info.Ended {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-changed:
		case <-ticker.C:
			if ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(webSocketWriteTimeout)) != nil {
				return
			}
		}
	}
	_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.ClosePolicyViolation, http.StatusText(http.StatusForbidden)), time.Now().Add(time.Second))
}
