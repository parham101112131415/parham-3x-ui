import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Alert, Button, Form, Input, InputNumber, Modal, Select, Typography, message } from 'antd';

import { bulkCreateFromNames } from '@/api/queries/useClientExtras';
import type { BulkCreateFromNamesResult, ClientPlan } from '@/api/queries/useClientExtras';
import type { InboundOption } from '@/hooks/useClients';
import { formatInboundLabel } from '@/lib/inbounds/label';
import { GB_BYTES, copyText, readLastCreateDefaults } from './clientDefaults';
import PlanSelect from './PlanSelect';

const MULTI_CLIENT_PROTOCOLS = new Set([
  'shadowsocks',
  'vless',
  'vmess',
  'trojan',
  'hysteria',
  'wireguard',
  'mtproto',
  'amneziawg',
  'tuic',
  'masque',
]);

// Paste-a-list bulk create (item 35): one client per line, subId = name, so
// each returned sub link ends with the customer's name.
export default function BulkCreateFromNamesModal({
  open,
  inbounds,
  groups,
  onOpenChange,
  onCreated,
}: {
  open: boolean;
  inbounds: InboundOption[];
  groups: string[];
  onOpenChange: (open: boolean) => void;
  onCreated: () => void;
}) {
  const { t } = useTranslation();
  const [messageApi, messageContextHolder] = message.useMessage();
  const [namesText, setNamesText] = useState('');
  const [plan, setPlan] = useState<ClientPlan | null>(null);
  const [totalGB, setTotalGB] = useState(0);
  const [durationDays, setDurationDays] = useState(0);
  const [inboundIds, setInboundIds] = useState<number[]>([]);
  const [group, setGroup] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const [result, setResult] = useState<BulkCreateFromNamesResult | null>(null);

  const [prevOpen, setPrevOpen] = useState(false);
  if (open !== prevOpen) {
    setPrevOpen(open);
    if (open) {
      const defaults = readLastCreateDefaults();
      setNamesText('');
      setPlan(null);
      setTotalGB(defaults.totalGB);
      setDurationDays(defaults.durationDays);
      setInboundIds([]);
      setGroup('');
      setResult(null);
    }
  }

  const inboundOptions = useMemo(
    () =>
      (inbounds || [])
        .filter((ib) => MULTI_CLIENT_PROTOCOLS.has(ib.protocol || '') && ib.enable)
        .map((ib) => ({ label: formatInboundLabel(ib.tag, ib.remark), value: ib.id })),
    [inbounds],
  );

  const created = result?.created ?? [];
  const skipped = result?.skipped ?? [];
  const allLinks = created.flatMap((c) => c.subLinks ?? []);

  async function handleOk() {
    const names = namesText
      .split('\n')
      .map((n) => n.trim())
      .filter(Boolean);
    if (names.length === 0) {
      messageApi.warning(t('pages.clients.bulkCreateNamesRequired'));
      return;
    }
    if (inboundIds.length === 0) {
      messageApi.warning(t('pages.clients.bulkCreateInboundsRequired'));
      return;
    }
    setSubmitting(true);
    try {
      const msg = await bulkCreateFromNames({
        names,
        planId: plan?.id,
        totalGB: plan ? undefined : Math.round(totalGB * GB_BYTES),
        durationDays: plan ? undefined : Math.trunc(durationDays),
        inboundIds,
        group: group.trim() || undefined,
      });
      if (!msg?.success || !msg.obj) {
        messageApi.error(msg?.msg || t('somethingWentWrong'));
        return;
      }
      setResult(msg.obj);
      if ((msg.obj.created ?? []).length > 0) onCreated();
    } finally {
      setSubmitting(false);
    }
  }

  async function copyAll() {
    const text = created.map((c) => [c.email, ...(c.subLinks ?? [])].join('\n')).join('\n\n');
    if (await copyText(text)) messageApi.success(t('copySuccess'));
  }

  return (
    <>
      {messageContextHolder}
      <Modal
        open={open}
        title={t('pages.clients.bulkCreateFromNames')}
        okText={result ? t('pages.clients.bulkCreateAgain') : t('create')}
        cancelText={t('cancel')}
        confirmLoading={submitting}
        destroyOnHidden
        width={640}
        onOk={handleOk}
        onCancel={() => onOpenChange(false)}
      >
        <Form layout="vertical">
          <Form.Item
            label={t('pages.clients.bulkCreateNamesLabel')}
            extra={t('pages.clients.bulkCreateNamesHint')}
            required
          >
            <Input.TextArea
              rows={6}
              aria-label={t('pages.clients.bulkCreateNamesLabel')}
              value={namesText}
              placeholder={t('pages.clients.bulkCreateNamesPlaceholder')}
              onChange={(e) => setNamesText(e.target.value)}
            />
          </Form.Item>
          <Form.Item label={t('pages.clients.plan')}>
            <PlanSelect value={plan?.id ?? null} onChange={setPlan} />
          </Form.Item>
          {!plan && (
            <>
              <Form.Item label={t('pages.clients.totalGB')}>
                <InputNumber
                  style={{ width: '100%' }}
                  min={0}
                  step={1}
                  aria-label={t('pages.clients.totalGB')}
                  value={totalGB}
                  onChange={(v) => setTotalGB(Number(v) || 0)}
                />
              </Form.Item>
              <Form.Item label={t('pages.clients.expireDays')}>
                <InputNumber
                  style={{ width: '100%' }}
                  min={0}
                  step={1}
                  precision={0}
                  aria-label={t('pages.clients.expireDays')}
                  value={durationDays}
                  onChange={(v) => setDurationDays(Number(v) || 0)}
                />
              </Form.Item>
            </>
          )}
          <Form.Item label={t('pages.clients.attachedInbounds')} required>
            <Select
              mode="multiple"
              style={{ width: '100%' }}
              aria-label={t('pages.clients.attachedInbounds')}
              value={inboundIds}
              options={inboundOptions}
              placeholder={t('pages.clients.selectInbound')}
              onChange={setInboundIds}
            />
          </Form.Item>
          <Form.Item label={t('pages.clients.group')}>
            <Select
              showSearch
              allowClear
              style={{ width: '100%' }}
              aria-label={t('pages.clients.group')}
              value={group || undefined}
              placeholder={t('pages.clients.groupPlaceholder')}
              options={groups.map((g) => ({ value: g, label: g }))}
              onChange={(v) => setGroup(v ?? '')}
            />
          </Form.Item>
        </Form>

        {result && (
          <>
            <Alert
              type={created.length > 0 ? 'success' : 'warning'}
              showIcon
              style={{ marginBottom: 12 }}
              title={t('pages.clients.bulkCreateResult', {
                created: created.length,
                skipped: skipped.length,
              })}
            />
            {created.length > 0 && (
              <>
                <Button
                  size="small"
                  style={{ marginBottom: 8 }}
                  disabled={allLinks.length === 0}
                  onClick={copyAll}
                >
                  {t('pages.clients.subLinksCopyAll')}
                </Button>
                <Input.TextArea
                  rows={Math.min(10, Math.max(3, created.length * 2))}
                  readOnly
                  aria-label={t('pages.clients.subLinks')}
                  dir="ltr"
                  value={created
                    .map((c) => [c.email, ...(c.subLinks ?? [])].join('\n'))
                    .join('\n\n')}
                />
              </>
            )}
            {skipped.length > 0 && (
              <div style={{ marginTop: 12 }}>
                <Typography.Text strong>{t('pages.clients.bulkSkipped')}</Typography.Text>
                {skipped.map((s, i) => (
                  <div key={`${s.email}-${i}`}>
                    <Typography.Text dir="ltr">{s.email}</Typography.Text>
                    {' — '}
                    <Typography.Text type="secondary">{s.reason}</Typography.Text>
                  </div>
                ))}
              </div>
            )}
          </>
        )}
      </Modal>
    </>
  );
}
