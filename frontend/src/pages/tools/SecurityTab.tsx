import { useCallback, useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, Card, Col, Input, Popconfirm, Row, Space, Table, Tag } from 'antd';
import type { ColumnsType } from 'antd/es/table';

import { HttpUtil } from '@/utils';
import { JSON_HEADERS, fmtUnix } from './api';

interface PanelSession {
  id: number;
  username: string;
  ip: string;
  loginIp: string;
  device: string;
  browser: string;
  os: string;
  city: string;
  country: string;
  isp: string;
  loginAt: number;
  lastSeenAt: number;
  current: boolean;
}

interface AuditItem {
  id: number;
  username: string;
  ip: string;
  action: string;
  target: string;
  status: number;
  success: boolean;
  detail: string;
  createdAt: number;
}

interface AuditPage {
  items: AuditItem[];
  total: number;
  page: number;
  pageSize: number;
}

interface LimiterEntry {
  ip: string;
  username: string;
  failures: number;
  blocked: boolean;
  blockedUntil?: number;
}

interface LimiterStatus {
  maxFailures: number;
  windowSecs: number;
  cooldownSecs: number;
  entries: LimiterEntry[];
}

export default function SecurityTab() {
  const { t } = useTranslation();
  const [sessions, setSessions] = useState<PanelSession[]>([]);
  const [sessionsBusy, setSessionsBusy] = useState(true);
  const [audit, setAudit] = useState<AuditPage | null>(null);
  const [auditBusy, setAuditBusy] = useState(true);
  const [auditQuery, setAuditQuery] = useState('');
  const [limiter, setLimiter] = useState<LimiterStatus | null>(null);

  const loadSessions = useCallback(async () => {
    try {
      const msg = await HttpUtil.get<PanelSession[]>('/panel/api/security/sessions', undefined, {
        silent: true,
      });
      if (msg?.success && Array.isArray(msg.obj)) setSessions(msg.obj);
    } finally {
      setSessionsBusy(false);
    }
  }, []);

  const loadAudit = useCallback(
    async (page: number, pageSize: number) => {
      try {
        const msg = await HttpUtil.get<AuditPage>(
          '/panel/api/security/audit',
          { page, pageSize, q: auditQuery.trim() || undefined },
          { silent: true },
        );
        if (msg?.success && msg.obj) setAudit(msg.obj);
      } finally {
        setAuditBusy(false);
      }
    },
    [auditQuery],
  );

  const loadLimiter = useCallback(async () => {
    const msg = await HttpUtil.get<LimiterStatus>('/panel/api/security/loginLimiter', undefined, {
      silent: true,
    });
    if (msg?.success && msg.obj) setLimiter(msg.obj);
  }, []);

  useEffect(() => {
    void loadSessions();
    void loadAudit(1, 20);
    void loadLimiter();
    // Initial load only; audit search re-runs via its button/Enter.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  async function kick(id: number) {
    const msg = await HttpUtil.post(`/panel/api/security/sessions/kick/${id}`);
    if (msg?.success) {
      setSessionsBusy(true);
      await loadSessions();
    }
  }

  async function kickOthers() {
    const msg = await HttpUtil.post('/panel/api/security/sessions/kickOthers');
    if (msg?.success) {
      setSessionsBusy(true);
      await loadSessions();
    }
  }

  async function unblock(entry: LimiterEntry) {
    const msg = await HttpUtil.post(
      '/panel/api/security/loginLimiter/unblock',
      { ip: entry.ip, username: entry.username },
      JSON_HEADERS,
    );
    if (msg?.success) await loadLimiter();
  }

  const sessionColumns: ColumnsType<PanelSession> = [
    {
      title: t('username'),
      dataIndex: 'username',
      render: (name: string, row) => (
        <Space>
          {name}
          {row.current && <Tag color="green">{t('pages.tools.sec.currentSession')}</Tag>}
        </Space>
      ),
    },
    { title: 'IP', dataIndex: 'ip', render: (ip: string) => <span dir="ltr">{ip}</span> },
    {
      title: t('pages.tools.sec.location'),
      render: (_, row) => [row.city, row.country].filter(Boolean).join(', ') || '—',
    },
    { title: 'ISP', dataIndex: 'isp', render: (v: string) => v || '—' },
    {
      title: t('pages.tools.sec.device'),
      render: (_, row) => [row.device, row.os].filter(Boolean).join(' · ') || '—',
    },
    { title: t('pages.tools.sec.browser'), dataIndex: 'browser', render: (v: string) => v || '—' },
    {
      title: t('pages.tools.sec.loginAt'),
      dataIndex: 'loginAt',
      render: (v: number) => fmtUnix(v),
    },
    {
      title: t('pages.tools.sec.lastSeen'),
      dataIndex: 'lastSeenAt',
      render: (v: number) => fmtUnix(v),
    },
    {
      title: '',
      width: 110,
      render: (_, row) =>
        row.current ? null : (
          <Popconfirm
            title={t('pages.tools.sec.kickConfirm')}
            onConfirm={() => kick(row.id)}
            okText={t('pages.tools.sec.kick')}
          >
            <Button size="small" danger>
              {t('pages.tools.sec.kick')}
            </Button>
          </Popconfirm>
        ),
    },
  ];

  const auditColumns: ColumnsType<AuditItem> = [
    {
      title: t('pages.tools.sec.time'),
      dataIndex: 'createdAt',
      width: 180,
      render: (v: number) => fmtUnix(v),
    },
    { title: t('username'), dataIndex: 'username', width: 130 },
    {
      title: 'IP',
      dataIndex: 'ip',
      width: 140,
      render: (ip: string) => <span dir="ltr">{ip}</span>,
    },
    { title: t('pages.tools.sec.action'), dataIndex: 'action', width: 200 },
    { title: t('pages.tools.sec.target'), dataIndex: 'target', render: (v: string) => v || '—' },
    {
      title: t('status'),
      width: 110,
      render: (_, row) => (
        <Tag color={row.success ? 'green' : 'red'}>{row.status || (row.success ? 'OK' : '—')}</Tag>
      ),
    },
    { title: t('pages.tools.sec.detail'), dataIndex: 'detail', render: (v: string) => v || '—' },
  ];

  const limiterColumns: ColumnsType<LimiterEntry> = [
    { title: 'IP', dataIndex: 'ip', render: (ip: string) => <span dir="ltr">{ip}</span> },
    { title: t('username'), dataIndex: 'username' },
    { title: t('pages.tools.sec.failures'), dataIndex: 'failures', width: 100 },
    {
      title: t('status'),
      width: 220,
      render: (_, row) =>
        row.blocked ? (
          <Tag color="red">
            {t('pages.tools.sec.blockedUntil', { time: fmtUnix(row.blockedUntil) })}
          </Tag>
        ) : (
          <Tag>{t('pages.tools.sec.tracked')}</Tag>
        ),
    },
    {
      title: '',
      width: 120,
      render: (_, row) => (
        <Button size="small" onClick={() => unblock(row)}>
          {t('pages.tools.sec.unblock')}
        </Button>
      ),
    },
  ];

  return (
    <Row gutter={[16, 16]}>
      <Col span={24}>
        <Card
          title={t('pages.tools.sec.sessionsTitle')}
          extra={
            <Space>
              <Button
                loading={sessionsBusy}
                onClick={() => {
                  setSessionsBusy(true);
                  void loadSessions();
                }}
              >
                {t('refresh')}
              </Button>
              <Popconfirm
                title={t('pages.tools.sec.kickOthersConfirm')}
                onConfirm={kickOthers}
                okText={t('pages.tools.sec.kickOthers')}
              >
                <Button danger>{t('pages.tools.sec.kickOthers')}</Button>
              </Popconfirm>
            </Space>
          }
        >
          <Table<PanelSession>
            size="small"
            pagination={false}
            loading={sessionsBusy}
            rowKey="id"
            columns={sessionColumns}
            dataSource={sessions}
            scroll={{ x: 'max-content' }}
          />
        </Card>
      </Col>

      <Col span={24}>
        <Card
          title={t('pages.tools.sec.limiterTitle')}
          extra={<Button onClick={loadLimiter}>{t('refresh')}</Button>}
        >
          {limiter && (
            <div style={{ marginBottom: 12, opacity: 0.75 }}>
              {t('pages.tools.sec.limiterPolicy', {
                max: limiter.maxFailures,
                window: Math.round(limiter.windowSecs / 60),
                cooldown: Math.round(limiter.cooldownSecs / 60),
              })}
            </div>
          )}
          <Table<LimiterEntry>
            size="small"
            pagination={false}
            rowKey={(row) => `${row.ip}|${row.username}`}
            columns={limiterColumns}
            dataSource={limiter?.entries ?? []}
            scroll={{ x: 'max-content' }}
            locale={{ emptyText: t('pages.tools.sec.limiterEmpty') }}
          />
        </Card>
      </Col>

      <Col span={24}>
        <Card
          title={t('pages.tools.sec.auditTitle')}
          extra={
            <Space.Compact>
              <Input
                aria-label={t('search')}
                value={auditQuery}
                placeholder={t('search')}
                allowClear
                onChange={(e) => setAuditQuery(e.target.value)}
                onPressEnter={() => {
                  setAuditBusy(true);
                  void loadAudit(1, audit?.pageSize ?? 20);
                }}
                style={{ width: 220 }}
              />
              <Button
                onClick={() => {
                  setAuditBusy(true);
                  void loadAudit(1, audit?.pageSize ?? 20);
                }}
              >
                {t('search')}
              </Button>
            </Space.Compact>
          }
        >
          <Table<AuditItem>
            size="small"
            loading={auditBusy}
            rowKey="id"
            columns={auditColumns}
            dataSource={audit?.items ?? []}
            scroll={{ x: 'max-content' }}
            pagination={{
              current: audit?.page ?? 1,
              pageSize: audit?.pageSize ?? 20,
              total: audit?.total ?? 0,
              showSizeChanger: true,
              onChange: (page, pageSize) => {
                setAuditBusy(true);
                void loadAudit(page, pageSize);
              },
            }}
          />
        </Card>
      </Col>
    </Row>
  );
}
