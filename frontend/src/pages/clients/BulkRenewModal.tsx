import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Alert, Form, Input, InputNumber, Modal, Radio, Select, message } from 'antd';

import { bulkRenewClients } from '@/api/queries/useClientExtras';
import type { BulkRenewScope } from '@/api/queries/useClientExtras';
import { GB_BYTES } from './clientDefaults';

// Bulk renew (item 20): add days and/or traffic to all clients, one group,
// or an explicit email list. Unlimited clients are skipped by the backend
// and reported back per email.
export default function BulkRenewModal({
  open,
  groups,
  initialEmails,
  onOpenChange,
  onRenewed,
}: {
  open: boolean;
  groups: string[];
  initialEmails: string[];
  onOpenChange: (open: boolean) => void;
  onRenewed: () => void;
}) {
  const { t } = useTranslation();
  const [messageApi, messageContextHolder] = message.useMessage();
  const [scope, setScope] = useState<BulkRenewScope>('all');
  const [group, setGroup] = useState<string | undefined>(undefined);
  const [emailsText, setEmailsText] = useState('');
  const [addDays, setAddDays] = useState(30);
  const [addGB, setAddGB] = useState(0);
  const [submitting, setSubmitting] = useState(false);
  const [skipped, setSkipped] = useState<{ email: string; reason: string }[]>([]);

  useEffect(() => {
    if (!open) return;
    setScope(initialEmails.length > 0 ? 'emails' : 'all');
    setEmailsText(initialEmails.join('\n'));
    setGroup(undefined);
    setAddDays(30);
    setAddGB(0);
    setSkipped([]);
    // initialEmails is captured at open time on purpose.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

  async function handleOk() {
    const emails = emailsText
      .split(/[\n,]/)
      .map((e) => e.trim())
      .filter(Boolean);
    if (scope === 'group' && !group) {
      messageApi.warning(t('pages.clients.bulkRenewGroupRequired'));
      return;
    }
    if (scope === 'emails' && emails.length === 0) {
      messageApi.warning(t('pages.clients.bulkRenewEmailsRequired'));
      return;
    }
    if (!addDays && !addGB) {
      messageApi.warning(t('pages.clients.bulkRenewNothing'));
      return;
    }
    setSubmitting(true);
    try {
      const msg = await bulkRenewClients({
        scope,
        group: scope === 'group' ? group : undefined,
        emails: scope === 'emails' ? emails : undefined,
        addDays: Math.trunc(addDays),
        addBytes: Math.round(addGB * GB_BYTES),
      });
      if (!msg?.success || !msg.obj) {
        messageApi.error(msg?.msg || t('somethingWentWrong'));
        return;
      }
      const skippedRows = msg.obj.skipped ?? [];
      setSkipped(skippedRows);
      onRenewed();
      if (skippedRows.length === 0) {
        messageApi.success(t('pages.clients.bulkRenewDone', { count: msg.obj.adjusted }));
        onOpenChange(false);
      } else {
        messageApi.warning(
          t('pages.clients.bulkRenewDoneMixed', {
            ok: msg.obj.adjusted,
            skipped: skippedRows.length,
          }),
        );
      }
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <>
      {messageContextHolder}
      <Modal
        open={open}
        title={t('pages.clients.bulkRenew')}
        okText={t('pages.clients.bulkRenewApply')}
        cancelText={t('cancel')}
        confirmLoading={submitting}
        destroyOnHidden
        onOk={handleOk}
        onCancel={() => onOpenChange(false)}
      >
        <Form layout="vertical">
          <Form.Item label={t('pages.clients.bulkRenewScope')}>
            <Radio.Group value={scope} onChange={(e) => setScope(e.target.value as BulkRenewScope)}>
              <Radio value="all">{t('pages.clients.bulkRenewScopeAll')}</Radio>
              <Radio value="group">{t('pages.clients.bulkRenewScopeGroup')}</Radio>
              <Radio value="emails">{t('pages.clients.bulkRenewScopeEmails')}</Radio>
            </Radio.Group>
          </Form.Item>
          {scope === 'group' && (
            <Form.Item label={t('pages.clients.group')} required>
              <Select
                showSearch
                style={{ width: '100%' }}
                value={group}
                aria-label={t('pages.clients.group')}
                placeholder={t('pages.clients.groupPlaceholder')}
                options={groups.map((g) => ({ value: g, label: g }))}
                onChange={setGroup}
              />
            </Form.Item>
          )}
          {scope === 'emails' && (
            <Form.Item label={t('pages.clients.bulkRenewEmailsLabel')} required>
              <Input.TextArea
                rows={5}
                dir="ltr"
                aria-label={t('pages.clients.bulkRenewEmailsLabel')}
                value={emailsText}
                onChange={(e) => setEmailsText(e.target.value)}
              />
            </Form.Item>
          )}
          <Form.Item label={t('pages.clients.addDays')}>
            <InputNumber
              style={{ width: '100%' }}
              step={1}
              precision={0}
              aria-label={t('pages.clients.addDays')}
              value={addDays}
              onChange={(v) => setAddDays(Number(v) || 0)}
            />
          </Form.Item>
          <Form.Item label={t('pages.clients.addTrafficGB')}>
            <InputNumber
              style={{ width: '100%' }}
              min={0}
              step={1}
              aria-label={t('pages.clients.addTrafficGB')}
              value={addGB}
              onChange={(v) => setAddGB(Number(v) || 0)}
            />
          </Form.Item>
        </Form>
        {skipped.length > 0 && (
          <Alert
            type="warning"
            showIcon
            title={t('pages.clients.bulkSkipped')}
            description={skipped.map((s) => `${s.email} — ${s.reason}`).join('\n')}
            style={{ whiteSpace: 'pre-line' }}
          />
        )}
      </Modal>
    </>
  );
}
