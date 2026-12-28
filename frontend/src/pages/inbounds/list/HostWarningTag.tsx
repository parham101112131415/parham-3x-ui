import { useTranslation } from 'react-i18next';
import { Tag, Tooltip } from 'antd';
import { WarningOutlined } from '@ant-design/icons';

import type { HostWarning } from './helpers';

// Enabled inbound with no usable host: subscription links carry no address.
export default function HostWarningTag({ warning }: { warning: HostWarning }) {
  const { t } = useTranslation();
  const noHost = warning === 'noHost';
  return (
    <Tooltip
      title={t(
        noHost ? 'pages.inbounds.noHostWarningHint' : 'pages.inbounds.hostsDisabledWarningHint',
      )}
    >
      <Tag color="warning" icon={<WarningOutlined aria-hidden />} style={{ marginInlineStart: 4 }}>
        {t(noHost ? 'pages.inbounds.noHostWarning' : 'pages.inbounds.hostsDisabledWarning')}
      </Tag>
    </Tooltip>
  );
}
