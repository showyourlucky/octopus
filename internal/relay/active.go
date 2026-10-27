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
	ID               uint64    `json:"id"`
	Model            string    `json:"model"`            // 客户端请求的模型名
	GroupID          int       `json:"group_id"`
	GroupName        string    `json:"group_name"`
	APIKeyName       string    `json:"api_key_name"`
	ChannelName      string    `json:"channel_name"`        // 当前尝试的渠道（未开始尝试时为空）
	ChannelKeyRemark string    `json:"channel_key_remark"`  // 当前尝试的渠道 Key 备注
	TargetModel      string    `json:"target_model"`        // 当前尝试的上游模型（未开始尝试时为空）
	AttemptNum       int       `json:"attempt_num"`         // 已开始的尝试轮数（1 = 首轮，>1 = 正在重试）
	Streaming        bool      `json:"streaming"`
	StartedAt        time.Time `json:"started_at"`
	Elapsed          float64   `json:"elapsed_seconds"` // ListActive 时计算
	OutputChars      int64     `json:"output_chars"`    // 已写出字符数（流式累计）
	// 首字时间；nil = 尚未出字。用指针是因为 time.Time 零值会序列化成
	// "0001-01-01T00:00:00Z"，前端拿它判空恒为真，所有请求都会被标成已出首字
	FirstTokenAt *time.Time `json:"first_token_at,omitempty"`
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

// UpdateActiveTarget 更新某请求当前尝试的渠道、Key 与上游模型，并递增尝试轮数。
// 每轮尝试开始时重置 FirstTokenAt：上一轮可能已出首字但最终失败重试，
// 不重置会让「已出首字」徽标在重试期间一直亮着，掩盖重试状态。
func UpdateActiveTarget(id uint64, channelName, keyRemark, targetModel string) {
	activeMu.Lock()
	if r, ok := activeRequests[id]; ok {
		r.ChannelName = channelName
		r.ChannelKeyRemark = keyRemark
		r.TargetModel = targetModel
		r.AttemptNum++
		r.FirstTokenAt = nil
	}
	activeMu.Unlock()
}

// SkipActiveAttempt 记录一次跳过决策（熔断/禁用/无Key/类型不兼容等），仅递增尝试轮数、不更新目标渠道。
// 与日志 attempts（balancer.Iterator 对跳过也计数）保持同一口径，前端「重试中」徽标才能和日志详情对上。
func SkipActiveAttempt(id uint64) {
	activeMu.Lock()
	if r, ok := activeRequests[id]; ok {
		r.AttemptNum++
	}
	activeMu.Unlock()
}

// UpdateActiveFirstToken 标记某请求已收到首字（仅首个调用生效）。
func UpdateActiveFirstToken(id uint64) {
	activeMu.Lock()
	if r, ok := activeRequests[id]; ok && r.FirstTokenAt == nil {
		now := time.Now()
		r.FirstTokenAt = &now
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
