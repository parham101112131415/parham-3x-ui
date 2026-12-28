import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Button,
  Empty,
  Form,
  Input,
  InputNumber,
  List,
  Modal,
  Popconfirm,
  Space,
  message,
} from 'antd';
import { DeleteOutlined, EditOutlined, PlusOutlined } from '@ant-design/icons';

import {
  createPlan,
  deletePlan,
  updatePlan,
  useClientPlans,
  useInvalidateClientPlans,
} from '@/api/queries/useClientExtras';
import type { ClientPlan } from '@/api/queries/useClientExtras';
import { GB_BYTES, planLabelParts } from './clientDefaults';

interface PlanDraft {
  name: string;
  totalGB: number;
  durationDays: number;
  price: number;
}

const EMPTY_DRAFT: PlanDraft = { name: '', totalGB: 0, durationDays: 0, price: 0 };

// Plan-template CRUD (item 17). Editing/deleting a plan never rewrites live
// clients — the backend only stamps quota/expiry when a plan is applied.
export default function PlansModal({
  open,
  onOpenChange,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useTranslation();
  const [messageApi, messageContextHolder] = message.useMessage();
  const { data: plans = [], isLoading } = useClientPlans(open);
  const invalidatePlans = useInvalidateClientPlans();
  const [editing, setEditing] = useState<ClientPlan | null>(null);
  const [draft, setDraft] = useState<PlanDraft | null>(null);
  const [saving, setSaving] = useState(false);

  function startCreate() {
    setEditing(null);
    setDraft({ ...EMPTY_DRAFT });
  }

  function startEdit(plan: ClientPlan) {
    setEditing(plan);
    setDraft({
      name: plan.name,
      totalGB: plan.totalGB > 0 ? Math.round((plan.totalGB / GB_BYTES) * 100) / 100 : 0,
      durationDays: plan.durationDays,
      price: plan.price,
    });
  }

  async function save() {
    if (!draft) return;
    if (!draft.name.trim()) {
      messageApi.warning(t('pages.clients.planNameRequired'));
      return;
    }
    setSaving(true);
    try {
      const input = {
        name: draft.name.trim(),
        totalGB: Math.round((Number(draft.totalGB) || 0) * GB_BYTES),
        durationDays: Math.trunc(Number(draft.durationDays) || 0),
        price: Math.trunc(Number(draft.price) || 0),
      };
      const msg = editing ? await updatePlan(editing.id, input) : await createPlan(input);
      if (!msg?.success) {
        messageApi.error(msg?.msg || t('somethingWentWrong'));
        return;
      }
      messageApi.success(t('pages.clients.planSaved'));
      setDraft(null);
      setEditing(null);
      await invalidatePlans();
    } finally {
      setSaving(false);
    }
  }

  async function remove(plan: ClientPlan) {
    const msg = await deletePlan(plan.id);
    if (!msg?.success) {
      messageApi.error(msg?.msg || t('somethingWentWrong'));
      return;
    }
    messageApi.success(t('pages.clients.planDeleted'));
    if (editing?.id === plan.id) {
      setEditing(null);
      setDraft(null);
    }
    await invalidatePlans();
  }

  return (
    <>
      {messageContextHolder}
      <Modal
        open={open}
        title={t('pages.clients.plans')}
        footer={null}
        destroyOnHidden
        onCancel={() => onOpenChange(false)}
      >
        {draft ? (
          <Form layout="vertical">
            <Form.Item label={t('pages.clients.planName')} required>
              <Input
                aria-label={t('pages.clients.planName')}
                value={draft.name}
                onChange={(e) => setDraft({ ...draft, name: e.target.value })}
              />
            </Form.Item>
            <Form.Item label={t('pages.clients.totalGB')}>
              <InputNumber
                style={{ width: '100%' }}
                min={0}
                step={1}
                aria-label={t('pages.clients.totalGB')}
                value={draft.totalGB}
                onChange={(v) => setDraft({ ...draft, totalGB: Number(v) || 0 })}
              />
            </Form.Item>
            <Form.Item label={t('pages.clients.expireDays')}>
              <InputNumber
                style={{ width: '100%' }}
                min={0}
                step={1}
                precision={0}
                aria-label={t('pages.clients.expireDays')}
                value={draft.durationDays}
                onChange={(v) => setDraft({ ...draft, durationDays: Number(v) || 0 })}
              />
            </Form.Item>
            <Form.Item label={t('pages.clients.planPrice')}>
              <InputNumber
                style={{ width: '100%' }}
                min={0}
                step={1}
                precision={0}
                aria-label={t('pages.clients.planPrice')}
                value={draft.price}
                onChange={(v) => setDraft({ ...draft, price: Number(v) || 0 })}
              />
            </Form.Item>
            <Space>
              <Button type="primary" loading={saving} onClick={save}>
                {editing ? t('save') : t('create')}
              </Button>
              <Button onClick={() => setDraft(null)}>{t('cancel')}</Button>
            </Space>
          </Form>
        ) : (
          <>
            <Button
              type="primary"
              icon={<PlusOutlined aria-hidden />}
              style={{ marginBottom: 12 }}
              onClick={startCreate}
            >
              {t('pages.clients.planCreate')}
            </Button>
            {plans.length === 0 && !isLoading ? (
              <Empty description={t('pages.clients.planEmpty')} />
            ) : (
              <List
                loading={isLoading}
                dataSource={plans}
                renderItem={(plan) => (
                  <List.Item
                    actions={[
                      <Button
                        key="edit"
                        size="small"
                        type="text"
                        icon={<EditOutlined aria-hidden />}
                        aria-label={t('edit')}
                        onClick={() => startEdit(plan)}
                      />,
                      <Popconfirm
                        key="delete"
                        title={t('pages.clients.planDeleteConfirm', { name: plan.name })}
                        okText={t('delete')}
                        okType="danger"
                        cancelText={t('cancel')}
                        onConfirm={() => remove(plan)}
                      >
                        <Button
                          size="small"
                          type="text"
                          danger
                          icon={<DeleteOutlined aria-hidden />}
                          aria-label={t('delete')}
                        />
                      </Popconfirm>,
                    ]}
                  >
                    <List.Item.Meta
                      title={plan.name}
                      description={`${planLabelParts(plan)}${plan.price > 0 ? ` — ${plan.price.toLocaleString()}` : ''}`}
                    />
                  </List.Item>
                )}
              />
            )}
          </>
        )}
      </Modal>
    </>
  );
}
