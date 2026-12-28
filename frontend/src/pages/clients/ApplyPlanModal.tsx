import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Checkbox, Form, Modal, Radio, message } from 'antd';

import { applyPlan } from '@/api/queries/useClientExtras';
import type { ClientPlan, PlanApplyMode } from '@/api/queries/useClientExtras';
import PlanSelect from './PlanSelect';

// Renew one client from a plan (item 17): extend adds the plan duration on
// top of the current expiry, fromNow restarts it from today.
export default function ApplyPlanModal({
  open,
  email,
  onOpenChange,
  onApplied,
}: {
  open: boolean;
  email: string;
  onOpenChange: (open: boolean) => void;
  onApplied: () => void;
}) {
  const { t } = useTranslation();
  const [messageApi, messageContextHolder] = message.useMessage();
  const [plan, setPlan] = useState<ClientPlan | null>(null);
  const [mode, setMode] = useState<PlanApplyMode>('extend');
  const [resetTraffic, setResetTraffic] = useState(false);
  const [submitting, setSubmitting] = useState(false);

  const [prevOpen, setPrevOpen] = useState(false);
  if (open !== prevOpen) {
    setPrevOpen(open);
    if (open) {
      setPlan(null);
      setMode('extend');
      setResetTraffic(false);
    }
  }

  async function handleOk() {
    if (!plan) {
      messageApi.warning(t('pages.clients.planSelectRequired'));
      return;
    }
    setSubmitting(true);
    try {
      const msg = await applyPlan(email, plan.id, mode, resetTraffic);
      if (!msg?.success) {
        messageApi.error(msg?.msg || t('somethingWentWrong'));
        return;
      }
      messageApi.success(t('pages.clients.planApplied'));
      onApplied();
      onOpenChange(false);
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <>
      {messageContextHolder}
      <Modal
        open={open}
        title={t('pages.clients.planApplyTitle', { email })}
        okText={t('pages.clients.planApply')}
        cancelText={t('cancel')}
        confirmLoading={submitting}
        destroyOnHidden
        onOk={handleOk}
        onCancel={() => onOpenChange(false)}
      >
        <Form layout="vertical">
          <Form.Item label={t('pages.clients.plan')} required>
            <PlanSelect value={plan?.id ?? null} onChange={setPlan} />
          </Form.Item>
          <Form.Item label={t('pages.clients.planMode')}>
            <Radio.Group value={mode} onChange={(e) => setMode(e.target.value as PlanApplyMode)}>
              <Radio value="extend">{t('pages.clients.planModeExtend')}</Radio>
              <Radio value="fromNow">{t('pages.clients.planModeFromNow')}</Radio>
            </Radio.Group>
          </Form.Item>
          <Checkbox checked={resetTraffic} onChange={(e) => setResetTraffic(e.target.checked)}>
            {t('pages.clients.planResetTraffic')}
          </Checkbox>
        </Form>
      </Modal>
    </>
  );
}
