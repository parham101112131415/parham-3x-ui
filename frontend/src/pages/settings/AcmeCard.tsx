import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Alert, Button, Input, Space, Switch, Tag } from 'antd';

import { HttpUtil } from '@/utils';
import { SettingListItem } from '@/components/ui';

interface AcmeStatus {
  enabled: boolean;
  domain: string;
  email: string;
  staging: boolean;
  hasCert: boolean;
  issuer?: string;
  notAfter?: string;
  daysLeft: number;
  expired: boolean;
  needsRenewal: boolean;
  lastError?: string;
}

interface AcmeIssueResult {
  status: AcmeStatus;
  restartRequired: boolean;
  message: string;
}

// Let's Encrypt (HTTP-01) issuance card. The backend writes the cert and
// points web/sub cert settings at it; both servers load keys at startup, so
// a successful issue/renew always ends with a restart prompt.
export default function AcmeCard() {
  const { t } = useTranslation();
  const [status, setStatus] = useState<AcmeStatus | null>(null);
  const [domain, setDomain] = useState('');
  const [email, setEmail] = useState('');
  const [staging, setStaging] = useState(false);
  const [autoRenew, setAutoRenew] = useState(true);
  const [busy, setBusy] = useState(false);
  const [restartRequired, setRestartRequired] = useState(false);

  useEffect(() => {
    let cancelled = false;
    (async () => {
      const msg = await HttpUtil.get<AcmeStatus>('/panel/api/acme/status', undefined, {
        silent: true,
      });
      if (cancelled || !msg?.success || !msg.obj) return;
      setStatus(msg.obj);
      setDomain(msg.obj.domain || '');
      setEmail(msg.obj.email || '');
      setStaging(!!msg.obj.staging);
      setAutoRenew(!!msg.obj.enabled);
    })();
    return () => {
      cancelled = true;
    };
  }, []);

  async function issue() {
    setBusy(true);
    try {
      const msg = await HttpUtil.post<AcmeIssueResult>(
        '/panel/api/acme/issue',
        {
          domain: domain.trim(),
          email: email.trim(),
          staging,
          enableAutoRenew: autoRenew,
        },
        { headers: { 'Content-Type': 'application/json' } },
      );
      if (msg?.success && msg.obj) {
        setStatus(msg.obj.status);
        setRestartRequired(!!msg.obj.restartRequired);
      }
    } finally {
      setBusy(false);
    }
  }

  async function renew() {
    setBusy(true);
    try {
      const msg = await HttpUtil.post<AcmeIssueResult>('/panel/api/acme/renew');
      if (msg?.success && msg.obj) {
        setStatus(msg.obj.status);
        setRestartRequired(!!msg.obj.restartRequired);
      }
    } finally {
      setBusy(false);
    }
  }

  return (
    <>
      <SettingListItem
        paddings="small"
        title={t('pages.settings.acmeTitle')}
        description={t('pages.settings.acmeDesc')}
      >
        {status?.hasCert ? (
          <Space wrap>
            <Tag color={status.expired ? 'red' : status.needsRenewal ? 'orange' : 'green'}>
              {status.expired
                ? t('pages.settings.acmeExpired')
                : t('pages.settings.acmeDaysLeft', { days: status.daysLeft })}
            </Tag>
            {status.notAfter && (
              <span>
                {t('pages.settings.acmeExpiresAt')}: {new Date(status.notAfter).toLocaleString()}
              </span>
            )}
            {status.issuer && <span>{status.issuer}</span>}
          </Space>
        ) : (
          <Tag>{t('pages.settings.acmeNoCert')}</Tag>
        )}
      </SettingListItem>
      {status?.lastError && (
        <Alert
          type="error"
          showIcon
          style={{ margin: '12px 20px' }}
          title={t('pages.settings.acmeLastError')}
          description={status.lastError}
        />
      )}
      {restartRequired && (
        <Alert
          type="warning"
          showIcon
          style={{ margin: '12px 20px' }}
          title={t('pages.settings.acmeRestartRequired')}
        />
      )}
      <SettingListItem paddings="small" title={t('pages.settings.acmeDomain')}>
        <Input
          value={domain}
          placeholder="panel.example.com"
          onChange={(e) => setDomain(e.target.value)}
        />
      </SettingListItem>
      <SettingListItem
        paddings="small"
        title={t('pages.settings.acmeEmail')}
        description={t('pages.settings.acmeEmailDesc')}
      >
        <Input
          value={email}
          placeholder="you@example.com"
          onChange={(e) => setEmail(e.target.value)}
        />
      </SettingListItem>
      <SettingListItem
        paddings="small"
        title={t('pages.settings.acmeAutoRenew')}
        description={t('pages.settings.acmeAutoRenewDesc')}
      >
        <Switch checked={autoRenew} onChange={setAutoRenew} />
      </SettingListItem>
      <SettingListItem
        paddings="small"
        title={t('pages.settings.acmeStaging')}
        description={t('pages.settings.acmeStagingDesc')}
      >
        <Switch checked={staging} onChange={setStaging} />
      </SettingListItem>
      <SettingListItem paddings="small">
        <Space wrap>
          <Button type="primary" loading={busy} disabled={!domain.trim()} onClick={issue}>
            {t('pages.settings.acmeIssue')}
          </Button>
          <Button loading={busy} disabled={!status?.domain} onClick={renew}>
            {t('pages.settings.acmeRenew')}
          </Button>
        </Space>
      </SettingListItem>
    </>
  );
}
