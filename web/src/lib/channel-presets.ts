import { ChannelType } from '@/api/endpoints/channel';

/**
 * 渠道服务商预设：一键填充渠道类型与 base_url。
 * 只在前端存在，不落库。
 *
 * base_url 末尾的 `#` 是 axonhub 出站转换器的约定：跳过自动追加的 /v1 版本段
 * （如智谱 /v4、方舟 /api/v3 这类自带版本段的端点，不写 `#` 会被拼成 /v4/v1/...）；
 * 该标记由后端在转发时消费，拉模型列表、延迟探测等路径拼接会自动剥离。
 */
export type ChannelPreset = {
    id: string;
    label: string;
    type: ChannelType;
    base_url: string;
    /**
     * 决策渠道的单批题目上限（对应后端 decision_batch_size）。
     * 只对已知上游硬上限的平台填写（Clef 64、阿里云 decision-model 16 等）；
     * 未公开上限的平台留空，表示 0 = 不分批（联合请求更省 state 计费）。
     */
    decision_batch_size?: number;
};

export const CHANNEL_PRESETS: ChannelPreset[] = [
    { id: 'openai', label: 'OpenAI', type: ChannelType.OpenAIChat, base_url: 'https://api.openai.com/v1' },
    { id: 'openai-response', label: 'OpenAI (Responses)', type: ChannelType.OpenAIResponse, base_url: 'https://api.openai.com/v1' },
    { id: 'anthropic', label: 'Anthropic', type: ChannelType.Anthropic, base_url: 'https://api.anthropic.com/v1' },
    { id: 'gemini', label: 'Gemini', type: ChannelType.Gemini, base_url: 'https://generativelanguage.googleapis.com/v1beta' },
    { id: 'deepseek', label: 'DeepSeek', type: ChannelType.OpenAIChat, base_url: 'https://api.deepseek.com/v1' },
    { id: 'volcengine', label: '火山引擎（豆包）', type: ChannelType.Volcengine, base_url: 'https://ark.cn-beijing.volces.com/api/v3' },
    { id: 'doubao-seed', label: '豆包 Seed', type: ChannelType.OpenAIChat, base_url: 'https://ark.cn-beijing.volces.com/api/v3#' },
    { id: 'volcengine-coding-plan', label: '火山方舟 Coding Plan', type: ChannelType.OpenAIChat, base_url: 'https://ark.cn-beijing.volces.com/api/coding/v3#' },
    { id: 'moonshot', label: 'Moonshot (Kimi)', type: ChannelType.OpenAIChat, base_url: 'https://api.moonshot.cn/v1' },
    { id: 'kimi-code', label: 'Kimi Code', type: ChannelType.OpenAIChat, base_url: 'https://api.kimi.com/coding/v1' },
    { id: 'zhipu', label: '智谱 GLM', type: ChannelType.OpenAIChat, base_url: 'https://open.bigmodel.cn/api/paas/v4#' },
    { id: 'glm-coding-plan', label: '智谱 GLM Coding Plan', type: ChannelType.OpenAIChat, base_url: 'https://open.bigmodel.cn/api/coding/paas/v4#' },
    { id: 'lingyi', label: '零一万物 (Yi)', type: ChannelType.OpenAIChat, base_url: 'https://api.lingyiwanwu.com/v1' },
    { id: 'minimax', label: 'MiniMax', type: ChannelType.OpenAIChat, base_url: 'https://api.minimax.chat/v1' },
    { id: 'siliconflow', label: '硅基流动', type: ChannelType.OpenAIChat, base_url: 'https://api.siliconflow.cn/v1' },
    { id: 'openrouter', label: 'OpenRouter', type: ChannelType.OpenAIChat, base_url: 'https://openrouter.ai/api/v1' },
    { id: 'groq', label: 'Groq', type: ChannelType.OpenAIChat, base_url: 'https://api.groq.com/openai/v1' },
    { id: 'xai', label: 'xAI (Grok)', type: ChannelType.OpenAIChat, base_url: 'https://api.x.ai/v1' },
    { id: 'qwen', label: '通义千问', type: ChannelType.OpenAIChat, base_url: 'https://dashscope.aliyuncs.com/compatible-mode/v1' },
    { id: 'qwen-token-plan', label: '通义千问 Token Plan', type: ChannelType.OpenAIChat, base_url: 'https://token-plan.maas.qianwenaiapi.com/compatible-mode/v1' },
    // 决策（System One）渠道：同一类型，只换 base_url。
    // Jev 官方 = api.typesafe.ai，Snap = api.subq.ai，阿里云 = compatible-mode/v1（其 /systemone 硬上限 16 题），
    // 本地 Kev = llama.cpp 起的 /v1/systemone。
    // decision_batch_size 只给已知硬上限的平台填，其余留空（0 = 不分批，联合请求更省 state 计费）。
    { id: 'systemone-jev', label: 'System One (Jev 官方)', type: ChannelType.SystemOne, base_url: 'https://api.typesafe.ai/v1' },
    { id: 'systemone-snap', label: 'System One (SubQ Snap)', type: ChannelType.SystemOne, base_url: 'https://api.subq.ai/v1' },
    { id: 'systemone-aliyun', label: 'System One (阿里云 decision-model)', type: ChannelType.SystemOne, base_url: 'https://dashscope.aliyuncs.com/compatible-mode/v1', decision_batch_size: 16 },
    { id: 'systemone-kev', label: 'System One (本地 Kev)', type: ChannelType.SystemOne, base_url: 'http://127.0.0.1:8080/v1' },
    // Cloudflare Workers AI：base_url 填账号级 OpenAI 兼容根地址 /accounts/<id>/ai/v1。
    // 出站构造会 TrimSuffix("/v1") 后拼 /run/{model}（即 /accounts/<id>/ai/run/...），
    // 末尾 /v1 只影响「刷新模型」（原始地址 + /models），缺了它拉不到模型列表。
    // 选预设后必须把 ACCOUNT_ID 换成真实账号 ID（保存时会校验）；Clef / Clef-flash 单批硬上限 64 题。
    { id: 'cloudflare-workers-ai', label: 'Cloudflare Workers AI', type: ChannelType.CloudflareWorkersAI, base_url: 'https://api.cloudflare.com/client/v4/accounts/ACCOUNT_ID/ai/v1', decision_batch_size: 64 },
];
