'use client';

import { useEffect, useMemo, useRef, useState } from 'react';
import { Check, ChevronDown, Loader2 } from 'lucide-react';
import { useTranslations } from 'next-intl';
import { useLogs, useActiveRequests } from '@/api/endpoints/log';
import { useGroupList } from '@/api/endpoints/group';
import { useChannelList } from '@/api/endpoints/channel';
import { useModelList } from '@/api/endpoints/model';
import { PageWrapper } from '@/components/common/PageWrapper';
import { LogCard } from './Item';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover';
import { cn } from '@/lib/utils';

type FilterOption = {
    value: string;
    label: string;
};

/**
 * 进行中请求区域：展示当前正在转发的请求（模型、渠道、耗时、已输出字符数），3 秒轮询。
 */
function ActiveRequestsSection() {
    const { data: active = [], isLoading } = useActiveRequests();
    const t = useTranslations('log');

    if (isLoading || active.length === 0) return null;

    return (
        <div className="rounded-2xl border border-primary/30 bg-primary/5 p-3">
            <div className="mb-2 flex items-center gap-2 text-sm font-medium">
                <Loader2 className="h-4 w-4 animate-spin text-primary" />
                {t('active.title', { count: active.length })}
            </div>
            <div className="space-y-1.5">
                {active.map((r) => {
                    const gotFirstToken = !!r.first_token_at;
                    const retrying = (r.attempt_num ?? 0) > 1;
                    return (
                        <div key={r.id} className="flex flex-wrap items-center gap-x-3 gap-y-1 rounded-xl bg-background/60 px-3 py-2 text-xs">
                            <span className="font-medium">{r.model}</span>
                            <span className="text-muted-foreground">{r.group_name}</span>
                            {r.channel_name && (
                                <span className="text-muted-foreground">
                                    {r.channel_name}
                                    {r.channel_key_remark ? ` · ${r.channel_key_remark}` : ''}
                                    {r.target_model ? ` → ${r.target_model}` : ''}
                                </span>
                            )}
                            {!r.channel_name && (
                                <span className="text-muted-foreground">{t('active.waiting')}</span>
                            )}
                            <span className="text-muted-foreground">
                                {r.elapsed_seconds.toFixed(1)}s
                            </span>
                            {r.streaming && r.output_chars > 0 && (
                                <span className="text-muted-foreground">
                                    {t('active.outputChars', { count: r.output_chars })}
                                </span>
                            )}
                            {/* 状态语义色：绿=已出首字，红=第 2 轮及以后的重试中，灰=首轮等待 */}
                            {gotFirstToken ? (
                                <span className="inline-flex items-center gap-1 rounded-full bg-emerald-500/15 px-2 py-0.5 text-[10px] text-emerald-600 dark:text-emerald-400">
                                    <Check className="size-3" />
                                    {t('active.firstToken')}
                                </span>
                            ) : retrying ? (
                                <span className="inline-flex items-center gap-1 rounded-full bg-destructive/15 px-2 py-0.5 text-[10px] text-destructive">
                                    <Loader2 className="size-3 animate-spin" />
                                    {t('active.retrying')}
                                </span>
                            ) : r.channel_name ? (
                                <span className="inline-flex items-center gap-1 rounded-full bg-muted px-2 py-0.5 text-[10px] text-muted-foreground">
                                    <Loader2 className="size-3 animate-spin" />
                                    {t('active.pending')}
                                </span>
                            ) : null}
                            {r.streaming && (
                                <span className="rounded-full bg-primary/15 px-2 py-0.5 text-[10px] text-primary">
                                    stream
                                </span>
                            )}
                            {r.api_key_name && (
                                <span className="ml-auto truncate text-muted-foreground" title={r.api_key_name}>
                                    {r.api_key_name}
                                </span>
                            )}
                        </div>
                    );
                })}
            </div>
        </div>
    );
}

function SearchableFilterSelect({
    value,
    onValueChange,
    options,
    allLabel,
    placeholder,
    searchPlaceholder,
    emptyText,
}: {
    value: string;
    onValueChange: (value: string) => void;
    options: FilterOption[];
    allLabel: string;
    placeholder: string;
    searchPlaceholder: string;
    emptyText: string;
}) {
    const [open, setOpen] = useState(false);
    const [keyword, setKeyword] = useState('');

    const filteredOptions = useMemo(() => {
        const term = keyword.trim().toLowerCase();
        if (!term) return options;
        return options.filter((option) => option.label.toLowerCase().includes(term));
    }, [keyword, options]);

    const selectedLabel = useMemo(() => {
        if (value === 'all') return allLabel;
        return options.find((option) => option.value === value)?.label ?? value;
    }, [allLabel, options, value]);

    return (
        <Popover
            open={open}
            onOpenChange={(nextOpen) => {
                setOpen(nextOpen);
                if (!nextOpen) {
                    setKeyword('');
                }
            }}
        >
            <PopoverTrigger asChild>
                <Button variant="outline" className="w-full justify-between font-normal">
                    <span className="truncate text-left">{selectedLabel || placeholder}</span>
                    <ChevronDown className="size-4 text-muted-foreground" />
                </Button>
            </PopoverTrigger>
            <PopoverContent align="start" className="w-[var(--radix-popover-trigger-width)] p-2">
                <Input
                    value={keyword}
                    onChange={(e) => setKeyword(e.target.value)}
                    placeholder={searchPlaceholder}
                    className="h-8"
                />
                <div className="mt-2 max-h-56 overflow-auto space-y-1">
                    <button
                        type="button"
                        onClick={() => {
                            onValueChange('all');
                            setOpen(false);
                        }}
                        className={cn(
                            'flex w-full items-center justify-between rounded-md px-2 py-1.5 text-sm hover:bg-accent',
                            value === 'all' && 'bg-accent'
                        )}
                    >
                        <span className="truncate">{allLabel}</span>
                        {value === 'all' && <Check className="size-4 text-primary" />}
                    </button>
                    {filteredOptions.map((option) => (
                        <button
                            key={option.value}
                            type="button"
                            onClick={() => {
                                onValueChange(option.value);
                                setOpen(false);
                            }}
                            className={cn(
                                'flex w-full items-center justify-between rounded-md px-2 py-1.5 text-sm hover:bg-accent',
                                value === option.value && 'bg-accent'
                            )}
                        >
                            <span className="truncate">{option.label}</span>
                            {value === option.value && <Check className="size-4 text-primary" />}
                        </button>
                    ))}
                    {filteredOptions.length === 0 && (
                        <div className="px-2 py-2 text-xs text-muted-foreground">{emptyText}</div>
                    )}
                </div>
            </PopoverContent>
        </Popover>
    );
}

/**
 * 日志页面组件
 * - 初始加载20条历史日志
 * - SSE 实时推送新日志
 * - 滚动自动加载更多
 */
export function Log() {
    const t = useTranslations('log');
    const [selectedGroup, setSelectedGroup] = useState('all');
    const [selectedModel, setSelectedModel] = useState('all');
    const [selectedRetried, setSelectedRetried] = useState<'all' | 'yes' | 'no'>('all');
    const [selectedChannel, setSelectedChannel] = useState('all');

    const { logs, hasMore, isLoading, isLoadingMore, loadMore } = useLogs({
        pageSize: 10,
        filters: {
            group: selectedGroup === 'all' ? '' : selectedGroup,
            model: selectedModel === 'all' ? '' : selectedModel,
            retried: selectedRetried,
            channel_id: selectedChannel === 'all' ? '' : selectedChannel,
        },
    });

    const { data: groups = [] } = useGroupList();
    const { data: channels = [] } = useChannelList();
    const { data: models = [] } = useModelList();

    const loadMoreRef = useRef<HTMLDivElement>(null);
    const armedRef = useRef(true);

    const groupOptions = useMemo(() => {
        const names = groups
            .map((group) => group.name?.trim())
            .filter((name): name is string => !!name);
        if (selectedGroup !== 'all') {
            names.push(selectedGroup);
        }
        return Array.from(new Set(names)).sort((a, b) => a.localeCompare(b));
    }, [groups, selectedGroup]);

    const modelOptions = useMemo(() => {
        const names = models
            .map((model) => model.name?.trim())
            .filter((name): name is string => !!name);
        if (selectedModel !== 'all') {
            names.push(selectedModel);
        }
        return Array.from(new Set(names)).sort((a, b) => a.localeCompare(b));
    }, [models, selectedModel]);

    const channelOptions = useMemo(() => {
        // value 用渠道 ID（改名不影响筛选），label 显示名称
        const options = channels
            .map((channel) => ({
                value: String(channel.raw.id),
                label: channel.raw.name?.trim() || `Channel ${channel.raw.id}`,
            }))
            .filter((opt) => !!opt.label);
        if (selectedChannel !== 'all' && !options.some((opt) => opt.value === selectedChannel)) {
            options.push({ value: selectedChannel, label: `Channel ${selectedChannel}` });
        }
        return options.sort((a, b) => a.label.localeCompare(b.label));
    }, [channels, selectedChannel]);

    const retriedOptions = useMemo<FilterOption[]>(() => [
        { value: 'yes', label: t('filter.retriedYes') },
        { value: 'no', label: t('filter.retriedNo') },
    ], [t]);

    useEffect(() => {
        const target = loadMoreRef.current;
        if (!target) return;

        const observer = new IntersectionObserver(
            (entries) => {
                const entry = entries[0];
                if (!entry) return;

                if (!entry.isIntersecting) {
                    armedRef.current = true;
                    return;
                }

                if (!armedRef.current) return;
                if (!hasMore || isLoading || isLoadingMore || logs.length === 0) return;

                armedRef.current = false;
                loadMore();
            },
            { rootMargin: '100px' }
        );

        observer.observe(target);
        return () => observer.disconnect();
    }, [hasMore, isLoading, isLoadingMore, loadMore, logs.length]);

    return (
        <PageWrapper className="grid h-full min-h-0 grid-cols-1 gap-4 overflow-y-auto overscroll-contain rounded-t-3xl pb-24 md:pb-4">
            <div className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-4 gap-2">
                <SearchableFilterSelect
                    value={selectedGroup}
                    onValueChange={setSelectedGroup}
                    options={groupOptions.map((group) => ({ value: group, label: group }))}
                    allLabel={t('filter.allGroups')}
                    placeholder={t('filter.group')}
                    searchPlaceholder={t('filter.searchPlaceholder')}
                    emptyText={t('filter.noResult')}
                />

                <SearchableFilterSelect
                    value={selectedModel}
                    onValueChange={setSelectedModel}
                    options={modelOptions.map((model) => ({ value: model, label: model }))}
                    allLabel={t('filter.allModels')}
                    placeholder={t('filter.model')}
                    searchPlaceholder={t('filter.searchPlaceholder')}
                    emptyText={t('filter.noResult')}
                />

                <SearchableFilterSelect
                    value={selectedRetried}
                    onValueChange={(value) => setSelectedRetried(value as 'all' | 'yes' | 'no')}
                    options={retriedOptions}
                    allLabel={t('filter.allRetries')}
                    placeholder={t('filter.retried')}
                    searchPlaceholder={t('filter.searchPlaceholder')}
                    emptyText={t('filter.noResult')}
                />

                <SearchableFilterSelect
                    value={selectedChannel}
                    onValueChange={setSelectedChannel}
                    options={channelOptions}
                    allLabel={t('filter.allChannels')}
                    placeholder={t('filter.channel')}
                    searchPlaceholder={t('filter.searchPlaceholder')}
                    emptyText={t('filter.noResult')}
                />
            </div>

            <ActiveRequestsSection />

            {logs.map((log) => (
                <LogCard key={`log-${log.id}`} log={log} />
            ))}

            <div ref={loadMoreRef} className="flex justify-center py-4">
                {hasMore && (isLoadingMore || isLoading) && (
                    <Loader2 className="h-6 w-6 animate-spin text-muted-foreground" />
                )}
                {!hasMore && logs.length > 0 && (
                    <span className="text-sm text-muted-foreground">{t('list.noMore')}</span>
                )}
            </div>
        </PageWrapper>
    );
}
