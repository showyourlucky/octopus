import { useState } from 'react';
import {
    MorphingDialogClose,
    MorphingDialogTitle,
    MorphingDialogDescription,
    useMorphingDialog,
} from '@/components/ui/morphing-dialog';
import { useCreateChannel, ChannelType, AutoGroupType } from '@/api/endpoints/channel';
import { useTranslations } from 'next-intl';
import { toast } from '@/components/common/Toast';
import { ChannelForm, hasPlaceholderAccountId, type ChannelFormData, DEFAULT_BASE_URLS, DEFAULT_KEY_LOAD_BALANCE_MODE } from './Form';

export function CreateDialogContent() {
    const { setIsOpen } = useMorphingDialog();
    const createChannel = useCreateChannel();
    const [formData, setFormData] = useState<ChannelFormData>({
        name: '',
        type: ChannelType.OpenAIChat,
        base_urls: [{ url: DEFAULT_BASE_URLS[ChannelType.OpenAIChat] || '', delay: 0 }],
        custom_header: [],
        channel_proxy: '',
        param_override: '',
        keys: [{ enabled: true, channel_key: '', remark: '' }],
        model: '',
        custom_model: '',
        auto_sync: false,
        auto_group: AutoGroupType.None,
        enabled: true,
        proxy: false,
        match_regex: '',
        enable_multi_key_retry: false,
        retry_count: 3,
        key_load_balance_mode: DEFAULT_KEY_LOAD_BALANCE_MODE,
        auto_ban_key_failures: 0,
        auto_enable_key: false,
        auto_enable_strategy: 'fixed',
        auto_enable_delay_min: 1440,
        auto_enable_backoff_max_min: 43200,
        auto_enable_daily_time: '00:00',
        decision_batch_size: 0,
        endpoint_path: '',
    });
    const t = useTranslations('channel.create');

    const handleSubmit = (event: React.FormEvent<HTMLFormElement>) => {
        event.preventDefault();
        const normalizedBaseUrls = (formData.base_urls ?? []).filter((u) => u.url.trim()).map((u) => ({
            url: u.url.trim(),
            delay: Number(u.delay || 0),
        }));
        const normalizedKeys = formData.keys
            .filter((k) => k.channel_key.trim())
            .map((k) => ({ enabled: k.enabled, channel_key: k.channel_key, remark: k.remark ?? '' }));
        const normalizedHeaders = (formData.custom_header ?? [])
            .map((h) => ({ header_key: h.header_key.trim(), header_value: h.header_value }))
            .filter((h) => h.header_key && h.header_value !== '');

        // Cloudflare Workers AI 的账号 ID 还没替换成真实值时不允许提交。
        if (hasPlaceholderAccountId(formData)) {
            toast.error(t('cloudflareAccountIdRequired'));
            return;
        }
        const channelProxy = formData.channel_proxy.trim();
        const paramOverride = formData.param_override.trim();
        createChannel.mutate(
            {
                name: formData.name,
                type: formData.type,
                enabled: formData.enabled,
                base_urls: normalizedBaseUrls,
                keys: normalizedKeys,
                model: formData.model,
                custom_model: formData.custom_model,
                proxy: formData.proxy,
                auto_sync: formData.auto_sync,
                auto_group: formData.auto_group,
                custom_header: normalizedHeaders,
                channel_proxy: channelProxy,
                param_override: paramOverride,
                match_regex: formData.match_regex.trim(),
                enable_multi_key_retry: formData.enable_multi_key_retry,
                retry_count: formData.retry_count,
                key_load_balance_mode: formData.key_load_balance_mode,
                auto_ban_key_failures: formData.auto_ban_key_failures,
                auto_enable_key: formData.auto_enable_key,
                auto_enable_strategy: formData.auto_enable_strategy,
                auto_enable_delay_min: formData.auto_enable_delay_min,
                auto_enable_backoff_max_min: formData.auto_enable_backoff_max_min,
                auto_enable_daily_time: formData.auto_enable_daily_time,
                decision_batch_size: formData.decision_batch_size,
                endpoint_path: formData.endpoint_path.trim(),
            },
            {
                onSuccess: () => {
                    setFormData({
                        name: '',
                        type: ChannelType.OpenAIChat,
                        base_urls: [{ url: DEFAULT_BASE_URLS[ChannelType.OpenAIChat] || '', delay: 0 }],
                        custom_header: [],
                        channel_proxy: '',
                        param_override: '',
                        keys: [{ enabled: true, channel_key: '', remark: '' }],
                        model: '',
                        custom_model: '',
                        auto_sync: false,
                        auto_group: AutoGroupType.None,
                        enabled: true,
                        proxy: false,
                        match_regex: '',
                        enable_multi_key_retry: false,
                        retry_count: 3,
                        key_load_balance_mode: DEFAULT_KEY_LOAD_BALANCE_MODE,
                        auto_ban_key_failures: 0,
                        auto_enable_key: false,
                        auto_enable_strategy: 'fixed',
                        auto_enable_delay_min: 1440,
                        auto_enable_backoff_max_min: 43200,
                        auto_enable_daily_time: '00:00',
                        decision_batch_size: 0,
                        endpoint_path: '',
                    });
                    setIsOpen(false);
                },
                onError: (error) => toast.error(t('createFailed'), { description: error.message }),
            });
    };

    return (
        <div className="w-screen max-w-full md:max-w-xl h-full min-h-0 flex flex-col">
            <MorphingDialogTitle className="shrink-0">
                <header className="mb-6 flex items-center justify-between">
                    <h2 className="text-2xl font-bold text-card-foreground">{t('dialogTitle')}</h2>
                    <MorphingDialogClose
                        className="relative right-0 top-0"
                        variants={{
                            initial: { opacity: 0, scale: 0.8 },
                            animate: { opacity: 1, scale: 1 },
                            exit: { opacity: 0, scale: 0.8 }
                        }}
                    />
                </header>
            </MorphingDialogTitle>
            <MorphingDialogDescription disableLayoutAnimation className="flex-1 min-h-0 overflow-auto">
                <ChannelForm
                    formData={formData}
                    onFormDataChange={setFormData}
                    onSubmit={handleSubmit}
                    isPending={createChannel.isPending}
                    submitText={t('submit')}
                    pendingText={t('submitting')}
                    idPrefix="new-channel"
                />
            </MorphingDialogDescription>
        </div>
    );
}
