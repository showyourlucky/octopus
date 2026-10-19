import { ChannelType } from '@/api/endpoints/channel';

/**
 * 渠道服务商预设：一键填充渠道类型与 base_url。
 * 只在前端存在，不落库。
 */
export type ChannelPreset = {
    id: string;
    label: string;
    type: ChannelType;
    base_url: string;
};

export const CHANNEL_PRESETS: ChannelPreset[] = [
    { id: 'openai', label: 'OpenAI', type: ChannelType.OpenAIChat, base_url: 'https://api.openai.com/v1' },
    { id: 'openai-response', label: 'OpenAI (Responses)', type: ChannelType.OpenAIResponse, base_url: 'https://api.openai.com/v1' },
    { id: 'anthropic', label: 'Anthropic', type: ChannelType.Anthropic, base_url: 'https://api.anthropic.com/v1' },
    { id: 'gemini', label: 'Gemini', type: ChannelType.Gemini, base_url: 'https://generativelanguage.googleapis.com/v1beta' },
    { id: 'deepseek', label: 'DeepSeek', type: ChannelType.OpenAIChat, base_url: 'https://api.deepseek.com/v1' },
    { id: 'volcengine', label: '火山引擎（豆包）', type: ChannelType.Volcengine, base_url: 'https://ark.cn-beijing.volces.com/api/v3' },
    { id: 'doubao-seed', label: '豆包 Seed', type: ChannelType.OpenAIChat, base_url: 'https://ark.cn-beijing.volces.com/api/v3' },
    { id: 'moonshot', label: 'Moonshot (Kimi)', type: ChannelType.OpenAIChat, base_url: 'https://api.moonshot.cn/v1' },
    { id: 'zhipu', label: '智谱 GLM', type: ChannelType.OpenAIChat, base_url: 'https://open.bigmodel.cn/api/paas/v4' },
    { id: 'lingyi', label: '零一万物 (Yi)', type: ChannelType.OpenAIChat, base_url: 'https://api.lingyiwanwu.com/v1' },
    { id: 'minimax', label: 'MiniMax', type: ChannelType.OpenAIChat, base_url: 'https://api.minimax.chat/v1' },
    { id: 'siliconflow', label: '硅基流动', type: ChannelType.OpenAIChat, base_url: 'https://api.siliconflow.cn/v1' },
    { id: 'openrouter', label: 'OpenRouter', type: ChannelType.OpenAIChat, base_url: 'https://openrouter.ai/api/v1' },
    { id: 'xai', label: 'xAI (Grok)', type: ChannelType.OpenAIChat, base_url: 'https://api.x.ai/v1' },
    { id: 'qwen', label: '通义千问', type: ChannelType.OpenAIChat, base_url: 'https://dashscope.aliyuncs.com/compatible-mode/v1' },
];
