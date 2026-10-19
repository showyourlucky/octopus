package relay

// 进行中请求可视化（简化版）：
//
// 在内存中登记每个正在转发的请求（模型、分组、渠道、已输出字符数），
// 前端通过 GET /api/v1/log/active 轮询展示。不含取消、不用 SSE，
// 纯展示用途。

import (
	"sync"
	"sync/atomic"
	"time"
)

// ActiveRequest 进行中的请求快照。
type ActiveRequest struct {
	ID          uint64    `json:"id"`
	Model       string    `json:"model"`        // 客户端请求的模型名
	GroupID     int       `json:"group_id"`
	GroupName   string    `json:"group_name"`
	APIKeyName  string    `json:"api_key_name"`
	ChannelName string    `json:"channel_name"` // 当前尝试的渠道（未开始尝试时为空）
	TargetModel string    `json:"target_model"` // 当前尝试的上游模型（未开始尝试时为空）
	Streaming   bool      `json:"streaming"`
	StartedAt   time.Time `json:"started_at"`
	Elapsed     float64   `json:"elapsed_seconds"` // ListActive 时计算
	OutputChars int64     `json:"output_chars"`    // 已写出字符数（流式累计）
}

var (
	activeMu       sync.Mutex
	activeRequests = make(map[uint64]*ActiveRequest)
	activeIDSeq    atomic.Uint64
)

// RegisterActive 登记一个新请求，返回请求 ID。
func RegisterActive(model string, groupID int, groupName, apiKeyName string, streaming bool) uint64 {
	id := activeIDSeq.Add(1)
	activeMu.Lock()
	activeRequests[id] = &ActiveRequest{
		ID:         id,
		Model:      model,
		GroupID:    groupID,
		GroupName:  groupName,
		APIKeyName: apiKeyName,
		Streaming:  streaming,
		StartedAt:  time.Now(),
	}
	activeMu.Unlock()
	return id
}

// UpdateActiveTarget 更新某请求当前尝试的渠道与上游模型。
func UpdateActiveTarget(id uint64, channelName, targetModel string) {
	activeMu.Lock()
	if r, ok := activeRequests[id]; ok {
		r.ChannelName = channelName
		r.TargetModel = targetModel
	}
	activeMu.Unlock()
}

// AddActiveOutput 累加某请求的已输出字符数。
func AddActiveOutput(id uint64, n int64) {
	activeMu.Lock()
	if r, ok := activeRequests[id]; ok {
		r.OutputChars += n
	}
	activeMu.Unlock()
}

// UnregisterActive 注销请求。
func UnregisterActive(id uint64) {
	activeMu.Lock()
	delete(activeRequests, id)
	activeMu.Unlock()
}

// ListActive 返回所有进行中请求的快照（按开始时间排序）。
func ListActive() []ActiveRequest {
	activeMu.Lock()
	defer activeMu.Unlock()
	now := time.Now()
	out := make([]ActiveRequest, 0, len(activeRequests))
	for _, r := range activeRequests {
		cp := *r
		cp.Elapsed = now.Sub(r.StartedAt).Seconds()
		out = append(out, cp)
	}
	// 按开始时间排序（冒泡即可，数量极少）
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j].StartedAt.Before(out[i].StartedAt) {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}
