import { useTranslation } from 'react-i18next';
import { Select } from 'antd';

import { useClientPlans } from '@/api/queries/useClientExtras';
import type { ClientPlan } from '@/api/queries/useClientExtras';
import { planLabelParts } from './clientDefaults';

interface PlanSelectProps {
  value: number | null;
  onChange: (plan: ClientPlan | null) => void;
  allowNone?: boolean;
  disabled?: boolean;
}

// Shared plan picker for create / renew / bulk-create. Value 0 in the select
// means "no plan" when allowNone; the parent keeps the plan object so it can
// preview quota/duration without a second lookup.
export default function PlanSelect({
  value,
  onChange,
  allowNone = true,
  disabled = false,
}: PlanSelectProps) {
  const { t } = useTranslation();
  const { data: plans = [], isLoading } = useClientPlans();
  return (
    <Select<number>
      style={{ width: '100%' }}
      value={value ?? 0}
      loading={isLoading}
      disabled={disabled}
      aria-label={t('pages.clients.plan')}
      placeholder={t('pages.clients.plan')}
      onChange={(id) => onChange(plans.find((p) => p.id === id) ?? null)}
      options={[
        ...(allowNone ? [{ value: 0, label: t('pages.clients.planNone') }] : []),
        ...plans.map((p) => ({
          value: p.id,
          label: `${p.name} — ${planLabelParts(p)}${p.price > 0 ? ` — ${p.price.toLocaleString()}` : ''}`,
        })),
      ]}
    />
  );
}
