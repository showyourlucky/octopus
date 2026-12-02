package relay

// axonhub/llm 接线层：inbound/outbound transformer 的选型与构造。
// 替换掉已删除的 internal/transformer 包。

import (
	"fmt"
	"io"
	"net/url"
	"strings"

	dbmodel "github.com/bestruirui/octopus/internal/model"
	"github.com/gin-gonic/gin"
	"github.com/go-playground/validator/v10"

	"github.com/looplj/axonhub/llm"
	"github.com/looplj/axonhub/llm/auth"
	"github.com/looplj/axonhub/llm/httpclient"
	"github.com/looplj/axonhub/llm/transformer"
	"github.com/looplj/axonhub/llm/transformer/anthropic"
	"github.com/looplj/axonhub/llm/transformer/cloudflare"
	"github.com/looplj/axonhub/llm/transformer/doubao"
	"github.com/looplj/axonhub/llm/transformer/gemini"
	"github.com/looplj/axonhub/llm/transformer/openai"
	"github.com/looplj/axonhub/llm/transformer/openai/responses"
	"github.com/looplj/axonhub/llm/transformer/typesafe"
)

// InboundType 入站协议类型（对应 /v1 下的五个端点）。
type InboundType int

const (
	InboundTypeOpenAIChat InboundType = iota
	InboundTypeOpenAIResponse
	InboundTypeAnthropic
	InboundTypeOpenAIEmbedding
	InboundTypeSystemOne
)

// inbound transformer 无状态，用单例。
var (
	inboundOpenAIChat      = openai.NewInboundTransformer()
	inboundOpenAIResponses = responses.NewInboundTransformer()
	inboundAnthropic       = anthropic.NewInboundTransformer()
	inboundOpenAIEmbedding = openai.NewEmbeddingInboundTransformer()
	inboundSystemOne       = typesafe.NewSystemOneInboundTransformer()
)

// getInbound 按入站协议类型返回 axonhub inbound transformer。
func getInbound(t InboundType) transformer.Inbound {
	switch t {
	case InboundTypeOpenAIChat:
		return inboundOpenAIChat
	case InboundTypeOpenAIResponse:
		return inboundOpenAIResponses
	case InboundTypeAnthropic:
		return inboundAnthropic
	case InboundTypeOpenAIEmbedding:
		return inboundOpenAIEmbedding
	case InboundTypeSystemOne:
		return inboundSystemOne
	default:
		return nil
	}
}

// getOutbound 按渠道类型构造 axonhub outbound transformer。
// 注意：每次调用都重新构造，不做缓存。transformer 在构造时固化 baseURL 与 key；
// 若缓存实例，管理后台修改渠道 base_url / 轮换 Key 后，relay 会继续用旧配置直到进程重启。
// 构造开销极小（struct 初始化 + URL 校验），老代码也是按次传参，无需缓存。
func getOutbound(typ dbmodel.OutboundType, baseURL, apiKey string) (transformer.Outbound, error) {
	return getOutboundWithEndpoint(typ, baseURL, apiKey, "")
}

// getOutboundWithEndpoint 在 getOutbound 的基础上叠加渠道级「端点路径覆盖」。
// 只对决策渠道（System One / Cloudflare Workers AI）生效：
//   - System One：覆盖库默认拼的 /systemone（例如填 /v1/decide 接 AutoTrust）；
//   - CF Workers AI：覆盖默认的 run 前缀（模型名仍拼在路径末尾）。
//
// 其他渠道类型忽略该参数，避免引入未验证的路径改写。
func getOutboundWithEndpoint(typ dbmodel.OutboundType, baseURL, apiKey, endpointPath string) (transformer.Outbound, error) {
	switch typ {
	case dbmodel.OutboundTypeOpenAIChat, dbmodel.OutboundTypeOpenAIEmbedding:
		// openai outbound 按 llm.RequestType 路由，chat 与 embedding 共用。
		return openai.NewOutboundTransformer(baseURL, apiKey)
	case dbmodel.OutboundTypeOpenAIResponse:
		return responses.NewOutboundTransformer(baseURL, apiKey)
	case dbmodel.OutboundTypeAnthropic:
		return anthropic.NewOutboundTransformer(baseURL, apiKey)
	case dbmodel.OutboundTypeGemini:
		return gemini.NewOutboundTransformer(baseURL, apiKey)
	case dbmodel.OutboundTypeVolcengine:
		// fork 的 volcengine 实际打 doubao-seed-*，对应 axonhub 的 doubao transformer。
		return doubao.NewOutboundTransformer(baseURL, apiKey)
	case dbmodel.OutboundTypeSystemOne:
		// 标准 System One 线格式（Jev / Snap / Kev / 自托管 Clef 等），只换 baseURL。
		if endpointPath == "" {
			return typesafe.NewOutboundTransformer(baseURL, apiKey)
		}
		return typesafe.NewOutboundTransformerWithConfig(&typesafe.Config{
			BaseURL:        baseURL,
			APIKeyProvider: auth.NewStaticKeyProvider(apiKey),
			// 填了覆盖路径后出站库不再自动补 /v1，而是 baseURL 与路径直接相加；
			// 预设的 baseURL 末尾本来就带 /v1，用户照提示填 /v1/decide 会拼出
			// /v1/v1/decide，只在真正转发时暴露成 404，所以这里剥掉重复的版本段。
			EndpointPath: dedupeVersionPath(baseURL, endpointPath),
		})
	case dbmodel.OutboundTypeCloudflareWorkersAI:
		// Workers AI 的 /run/{model} 原生路由 + result 信封，由 cloudflare 专用出站处理；
		// baseURL 应为账号级地址 https://api.cloudflare.com/client/v4/accounts/<id>/ai。
		return cloudflare.NewSystemOneOutboundTransformerWithConfig(&cloudflare.Config{
			BaseURL:        baseURL,
			APIKeyProvider: auth.NewStaticKeyProvider(apiKey),
			EndpointPath:   endpointPath,
		})
	default:
		return nil, fmt.Errorf("unsupported channel type: %d", typ)
	}
}

// dedupeVersionPath 去掉覆盖路径里与 baseURL 重复的版本段：
// 出站库在填了 EndpointPath 时是 baseURL 与路径字符串直接相加（不再自动补 /v1），
// 而预设的 baseURL 末尾本来就带 /v1，用户照界面提示填 /v1/decide 会拼出
// https://host/v1/v1/decide，只在真正转发时暴露成 404，所以在构造出站时统一纠正。
// 只给 System One 用：CF 出站会先 TrimSuffix("/v1") 再拼 /run，那里路径里的 /v1 是有意义的。
func dedupeVersionPath(baseURL, endpointPath string) string {
	if !strings.HasSuffix(strings.TrimRight(baseURL, "/"), "/v1") {
		return endpointPath
	}
	remainder := strings.TrimPrefix(endpointPath, "/v1")
	// 剥完为空（用户就是想打 /v1 本身）或不以 "/" 开头（例如 "/v1beta" 这样的别的版本名）
	// 时保持原样，避免把有意义的路径改坏。
	if remainder == "" || !strings.HasPrefix(remainder, "/") {
		return endpointPath
	}
	return remainder
}

// toHTTPClientRequest 把 gin 入站请求包成 axonhub inbound 吃的 httpclient.Request。
// inbound TransformRequest 只读 Body 与 Headers（Content-Type 校验），其余字段为透传/日志用。
func toHTTPClientRequest(c *gin.Context, body []byte) *httpclient.Request {
	req := c.Request
	return &httpclient.Request{
		Method:     req.Method,
		URL:        req.URL.String(),
		Path:       req.URL.Path,
		Query:      req.URL.Query(),
		Headers:    req.Header,
		Body:       body,
		RawRequest: req,
	}
}

// readBody 读完并恢复 gin 请求体（inbound 只读一次，这里统一处理）。
func readBody(c *gin.Context) ([]byte, error) {
	return io.ReadAll(c.Request.Body)
}

// validateLLMRequest 校验统一请求，并做 tool_call_id 兼容回填。
// axonhub/llm 的字段标签是 `validator:"..."`（不是 go-playground/validator 认识的 `validate:"..."`），
// Struct() 对这些标签恒为空操作，核心校验必须显式写。
// 旧版 InternalLLMRequest.Validate 的“messages 与 input 互斥”检查不再需要：
// Embedding 只由 embedding 入站转换器设置，且设置时同时置 RequestType=embedding，
// chat 端点不可能构造出两者同时存在的请求。
func validateLLMRequest(req *llm.Request) error {
	if req == nil {
		return fmt.Errorf("请求不能为空")
	}
	// axonhub 当前使用 validator 标签名，第三方 validator 不识别，因此补充核心字段校验。
	if strings.TrimSpace(req.Model) == "" {
		return fmt.Errorf("模型不能为空")
	}
	// Embedding 与 System One 请求不使用统一聊天请求的 Messages 字段。
	if req.RequestType == llm.RequestTypeSystemOne {
		if req.SystemOne == nil || len(req.SystemOne.Questions) == 0 {
			return fmt.Errorf("决策问题不能为空")
		}
	} else if req.RequestType != llm.RequestTypeEmbedding && len(req.Messages) == 0 {
		return fmt.Errorf("消息不能为空")
	}
	if err := validator.New().Struct(req); err != nil {
		return err
	}
	fillMissingToolCallIDsFromToolMessages(req)
	return nil
}

// fillMissingToolCallIDsFromToolMessages 把 assistant 消息里缺失 id 的 tool_call，
// 用紧随其后连续 tool 消息携带的 tool_call_id 按顺序回填。
// 部分客户端/自研网关发 tool 消息时不带 tool_call_id，上游严格校验会 400；
// 行为等价于迁移前 internal/transformer 的同名实现。
func fillMissingToolCallIDsFromToolMessages(req *llm.Request) {
	for msgIndex := 0; msgIndex < len(req.Messages); msgIndex++ {
		msg := &req.Messages[msgIndex]
		if msg.Role != "assistant" || len(msg.ToolCalls) == 0 {
			continue
		}

		candidates := make([]string, 0, len(msg.ToolCalls))
		for nextIndex := msgIndex + 1; nextIndex < len(req.Messages); nextIndex++ {
			nextMsg := req.Messages[nextIndex]
			if nextMsg.Role != "tool" {
				break
			}
			if nextMsg.ToolCallID == nil || *nextMsg.ToolCallID == "" {
				continue
			}
			candidates = append(candidates, *nextMsg.ToolCallID)
		}
		if len(candidates) == 0 {
			continue
		}

		used := make(map[string]struct{})
		for _, toolCall := range msg.ToolCalls {
			if toolCall.ID != "" {
				used[toolCall.ID] = struct{}{}
			}
		}

		candidateIndex := 0
		for toolCallIndex := range msg.ToolCalls {
			if msg.ToolCalls[toolCallIndex].ID != "" {
				continue
			}
			for candidateIndex < len(candidates) {
				candidate := candidates[candidateIndex]
				candidateIndex++
				if _, exists := used[candidate]; exists {
					continue
				}
				msg.ToolCalls[toolCallIndex].ID = candidate
				used[candidate] = struct{}{}
				break
			}
		}
	}
}

// applyQueryPassthrough 把客户端原始 query 参数拼到出站 URL 上。
// 行为与旧 transformer 一致：仅 Anthropic / Gemini 出站做透传。
func applyQueryPassthrough(typ dbmodel.OutboundType, hcReq *httpclient.Request, query url.Values) {
	if len(query) == 0 {
		return
	}
	if typ != dbmodel.OutboundTypeAnthropic && typ != dbmodel.OutboundTypeGemini {
		return
	}
	u, err := url.Parse(hcReq.URL)
	if err != nil {
		return
	}
	q := u.Query()
	for k, vs := range query {
		for _, v := range vs {
			q.Add(k, v)
		}
	}
	u.RawQuery = q.Encode()
	hcReq.URL = u.String()
}
