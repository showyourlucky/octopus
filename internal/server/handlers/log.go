package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/bestruirui/octopus/internal/model"
	"github.com/bestruirui/octopus/internal/op"
	"github.com/bestruirui/octopus/internal/relay"
	"github.com/bestruirui/octopus/internal/server/middleware"
	"github.com/bestruirui/octopus/internal/server/resp"
	"github.com/bestruirui/octopus/internal/server/router"
	"github.com/gin-gonic/gin"
)

func init() {
	router.NewGroupRouter("/api/v1/log").
		Use(middleware.Auth()).
		AddRoute(
			router.NewRoute("/list", http.MethodGet).
				Handle(listLog),
		).
		AddRoute(
			router.NewRoute("/clear", http.MethodDelete).
				Handle(clearLog),
		).
		AddRoute(
			router.NewRoute("/stream-token", http.MethodGet).
				Handle(getStreamToken),
		).
		AddRoute(
			router.NewRoute("/active", http.MethodGet).
				Handle(listActiveRequests),
		)

	router.NewGroupRouter("/api/v1/log").
		AddRoute(
			router.NewRoute("/stream", http.MethodGet).
				Handle(streamLog),
		)
}

func listLog(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "20"))
	startTimeStr := c.Query("start_time")
	endTimeStr := c.Query("end_time")

	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 20
	}

	var startTime, endTime *int
	if startTimeStr != "" && endTimeStr != "" {
		st, err := strconv.Atoi(startTimeStr)
		if err != nil {
			resp.Error(c, http.StatusBadRequest, err.Error())
			return
		}
		et, err := strconv.Atoi(endTimeStr)
		if err != nil {
			resp.Error(c, http.StatusBadRequest, err.Error())
			return
		}
		startTime = &st
		endTime = &et
	}

	filter, err := parseRelayLogFilter(c)
	if err != nil {
		resp.Error(c, http.StatusBadRequest, err.Error())
		return
	}

	logs, err := op.RelayLogList(c.Request.Context(), startTime, endTime, page, pageSize, filter)
	if err != nil {
		resp.Error(c, http.StatusInternalServerError, err.Error())
		return
	}

	resp.Success(c, logs)
}

func clearLog(c *gin.Context) {
	if err := op.RelayLogClear(c.Request.Context()); err != nil {
		resp.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	resp.Success(c, nil)
}

func getStreamToken(c *gin.Context) {
	token, err := op.RelayLogStreamTokenCreate()
	if err != nil {
		resp.Error(c, http.StatusInternalServerError, err.Error())
		return
	}
	resp.Success(c, gin.H{"token": token})
}

func streamLog(c *gin.Context) {
	token := c.Query("token")
	if token == "" || !op.RelayLogStreamTokenVerify(token) {
		resp.Error(c, http.StatusUnauthorized, "invalid stream token")
		return
	}

	op.RelayLogStreamTokenRevoke(token)

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")

	logChan := op.RelayLogSubscribe()
	defer op.RelayLogUnsubscribe(logChan)

	// 立即写出一条 SSE 注释并 Flush：连接建立后若长时间没有日志，空流会被反向代理缓冲，
	// 客户端迟迟收不到响应头之外的数据甚至判定超时；先发字节让代理立刻转发
	if _, err := c.Writer.Write([]byte(": connected\n\n")); err != nil {
		return
	}
	c.Writer.Flush()

	ctx := c.Request.Context()

	for {
		select {
		case <-ctx.Done():
			return
		case log, ok := <-logChan:
			if !ok {
				return
			}
			data, err := json.Marshal(log)
			if err != nil {
				continue
			}
			c.Writer.Write([]byte(fmt.Sprintf("data: %s\n\n", data)))
			c.Writer.Flush()
		}
	}
}

func parseRelayLogFilter(c *gin.Context) (*model.RelayLogListFilter, error) {
	group := strings.TrimSpace(c.Query("group"))
	modelName := strings.TrimSpace(c.Query("model"))
	channelIDStr := strings.TrimSpace(c.Query("channel_id"))
	retriedStr := strings.TrimSpace(c.Query("retried"))

	// 旧版本按渠道名筛选（?channel=xxx），已改为按渠道 ID（?channel_id=1）。
	// 这里显式拒绝旧参数：否则旧调用方会以为筛选生效，实际拿到未过滤的全量日志，
	// 属于静默错误——宁可报 400 让它立刻暴露。
	if channel := strings.TrimSpace(c.Query("channel")); channel != "" {
		return nil, fmt.Errorf("channel 参数已弃用，请改用 channel_id（渠道 ID）；旧参数按渠道名筛选且无法区分同名渠道")
	}

	if group == "" && modelName == "" && channelIDStr == "" && retriedStr == "" {
		return nil, nil
	}

	filter := &model.RelayLogListFilter{}
	if group != "" {
		filter.Group = &group
	}
	if modelName != "" {
		filter.Model = &modelName
	}
	if channelIDStr != "" {
		channelID, err := strconv.Atoi(channelIDStr)
		if err != nil {
			return nil, fmt.Errorf("invalid channel_id value")
		}
		filter.ChannelID = &channelID
	}
	if retriedStr != "" {
		retried, err := strconv.ParseBool(retriedStr)
		if err != nil {
			return nil, fmt.Errorf("invalid retried value")
		}
		filter.Retried = &retried
	}

	return filter, nil
}

// listActiveRequests 返回当前进行中的转发请求（可视化用）。
func listActiveRequests(c *gin.Context) {
	resp.Success(c, relay.ListActive())
}
