import { useEffect, useState } from 'react';
import { useTranslations } from 'next-intl';
import { type Channel, useCopyChannel } from '@/api/endpoints/channel';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import {
    Dialog,
    DialogContent,
    DialogDescription,
    DialogFooter,
    DialogHeader,
    DialogTitle,
} from '@/components/ui/dialog';
import { toast } from '@/components/common/Toast';

type CopyChannelDialogProps = {
    channel: Channel;
    open: boolean;
    onOpenChange: (open: boolean) => void;
};

/**
 * 渠道复制弹层：只让用户填新名称。
 * 实际复制在服务端完成（配置、Key、扩展字段全部继承，运行期统计清零），
 * 前端不参与字段搬运，避免以后新增渠道字段时忘记同步复制逻辑。
 */
export function CopyChannelDialog({ channel, open, onOpenChange }: CopyChannelDialogProps) {
    const t = useTranslations('channel.copy');
    const copyChannel = useCopyChannel();
    const [name, setName] = useState('');

    // 每次打开时用「原名 + 副本」预填，避免用户从空输入开始；关闭后不清空，
    // 由下一次打开重新覆盖，保证每次都是基于当前渠道名生成。
    useEffect(() => {
        if (!open) return;
        setName(t('defaultName', { name: channel.name }));
    }, [open, channel.name, t]);

    const trimmedName = name.trim();

    const handleSubmit = () => {
        if (!trimmedName || copyChannel.isPending) return;
        copyChannel.mutate(
            { id: channel.id, name: trimmedName },
            {
                onSuccess: () => {
                    toast.success(t('success'));
                    onOpenChange(false);
                },
                onError: (error) => toast.error(t('failed'), { description: error.message }),
            }
        );
    };

    return (
        <Dialog open={open} onOpenChange={onOpenChange}>
            <DialogContent className="rounded-3xl">
                <DialogHeader>
                    <DialogTitle>{t('title')}</DialogTitle>
                    <DialogDescription>{t('description', { name: channel.name })}</DialogDescription>
                </DialogHeader>

                <div className="space-y-2">
                    <label htmlFor="copy-channel-name" className="text-sm font-medium text-card-foreground">
                        {t('nameLabel')}
                    </label>
                    <Input
                        id="copy-channel-name"
                        value={name}
                        onChange={(event) => setName(event.target.value)}
                        onKeyDown={(event) => {
                            // 直接回车即可确认，省一次点击
                            if (event.key === 'Enter') {
                                event.preventDefault();
                                handleSubmit();
                            }
                        }}
                        autoFocus
                        className="rounded-xl"
                    />
                </div>

                <DialogFooter>
                    <Button type="button" variant="ghost" onClick={() => onOpenChange(false)}>
                        {t('cancel')}
                    </Button>
                    <Button type="button" onClick={handleSubmit} disabled={!trimmedName || copyChannel.isPending}>
                        {copyChannel.isPending ? t('copying') : t('submit')}
                    </Button>
                </DialogFooter>
            </DialogContent>
        </Dialog>
    );
}
