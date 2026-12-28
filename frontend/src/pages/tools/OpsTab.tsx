import { useCallback, useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, Card, Col, InputNumber, Popconfirm, Row, Space, Table, Tag } from 'antd';
import type { ColumnsType } from 'antd/es/table';
import { DownloadOutlined } from '@ant-design/icons';

import { HttpUtil, SizeFormatter } from '@/utils';
import { JSON_HEADERS, fmtUnix } from './api';

interface DailyTotal {
  date: string;
  up: number;
  down: number;
  total: number;
}

interface DailyTopClient {
  email: string;
  up: number;
  down: number;
  total: number;
}

interface DailyStats {
  days: DailyTotal[];
  topClients: DailyTopClient[];
}

interface LiveIP {
  ip: string;
  lastSeen: number;
  geo?: { city?: string; country?: string };
}

interface LiveConnection {
  email: string;
  ips: LiveIP[];
}

interface LiveConnections {
  source: string;
  connections: LiveConnection[];
}

interface RoutingPreset {
  name: string;
  description: string;
  applied: boolean;
}

export default function OpsTab() {
  const { t } = useTranslation();
  const [days, setDays] = useState(30);
  const [stats, setStats] = useState<DailyStats | null>(null);
  const [statsBusy, setStatsBusy] = useState(true);
  const [live, setLive] = useState<LiveConnections | null>(null);
  const [liveBusy, setLiveBusy] = useState(true);
  const [presets, setPresets] = useState<RoutingPreset[]>([]);
  const [presetBusy, setPresetBusy] = useState('');

  const loadStats = useCallback(async (d: number) => {
    try {
      const msg = await HttpUtil.get<DailyStats>(
        '/panel/api/ops/daily-stats',
        { days: d, top: 10 },
        { silent: true },
      );
      if (msg?.success && msg.obj) setStats(msg.obj);
    } finally {
      setStatsBusy(false);
    }
  }, []);

  const loadLive = useCallback(async () => {
    try {
      const msg = await HttpUtil.get<LiveConnections>(
        '/panel/api/ops/live-connections',
        undefined,
        {
          silent: true,
        },
      );
      if (msg?.success && msg.obj) setLive(msg.obj);
    } finally {
      setLiveBusy(false);
    }
  }, []);

  const loadPresets = useCallback(async () => {
    const msg = await HttpUtil.get<RoutingPreset[]>('/panel/api/ops/routing-presets', undefined, {
      silent: true,
    });
    if (msg?.success && Array.isArray(msg.obj)) setPresets(msg.obj);
  }, []);

  useEffect(() => {
    let cancelled = false;
    (async () => {
      await Promise.all([loadStats(30), loadLive()]);
      const msg = await HttpUtil.get<RoutingPreset[]>('/panel/api/ops/routing-presets', undefined, {
        silent: true,
      });
      if (!cancelled && msg?.success && Array.isArray(msg.obj)) setPresets(msg.obj);
    })();
    return () => {
      cancelled = true;
    };
  }, [loadStats, loadLive]);

  async function disconnect(email: string) {
    const msg = await HttpUtil.post(
      '/panel/api/ops/live-connections/disconnect',
      { email },
      JSON_HEADERS,
    );
    if (msg?.success) {
      setLiveBusy(true);
      await loadLive();
    }
  }

  async function togglePreset(preset: RoutingPreset) {
    setPresetBusy(preset.name);
    try {
      const action = preset.applied ? 'remove' : 'apply';
      const msg = await HttpUtil.post(`/panel/api/ops/routing-presets/${preset.name}/${action}`);
      if (msg?.success) await loadPresets();
    } finally {
      setPresetBusy('');
    }
  }

  function downloadCsv() {
    window.location.href =
      (window.X_UI_BASE_PATH || '') + `panel/api/ops/daily-stats/csv?days=${days}`;
  }

  const maxTotal = useMemo(() => Math.max(1, ...(stats?.days.map((d) => d.total) ?? [1])), [stats]);

  const topColumns: ColumnsType<DailyTopClient> = [
    { title: t('pages.tools.ops.client'), dataIndex: 'email' },
    {
      title: t('pages.index.upload'),
      dataIndex: 'up',
      render: (v: number) => SizeFormatter.sizeFormat(v),
    },
    {
      title: t('pages.index.download'),
      dataIndex: 'down',
      render: (v: number) => SizeFormatter.sizeFormat(v),
    },
    {
      title: t('pages.tools.ops.total'),
      dataIndex: 'total',
      render: (v: number) => <strong>{SizeFormatter.sizeFormat(v)}</strong>,
    },
  ];

  const liveColumns: ColumnsType<LiveConnection> = [
    { title: t('pages.tools.ops.client'), dataIndex: 'email' },
    {
      title: t('pages.tools.ops.ips'),
      render: (_, row) =>
        row.ips.length === 0 ? (
          '—'
        ) : (
          <Space wrap>
            {row.ips.map((entry) => (
              <Tag key={entry.ip} title={entry.lastSeen ? fmtUnix(entry.lastSeen) : undefined}>
                <span dir="ltr">{entry.ip}</span>
                {entry.geo?.country ? ` · ${entry.geo.country}` : ''}
                {entry.geo?.city ? ` ${entry.geo.city}` : ''}
              </Tag>
            ))}
          </Space>
        ),
    },
    {
      title: '',
      width: 140,
      render: (_, row) => (
        <Popconfirm
          title={t('pages.tools.ops.disconnectConfirm')}
          onConfirm={() => disconnect(row.email)}
          okText={t('pages.tools.ops.disconnect')}
        >
          <Button size="small" danger>
            {t('pages.tools.ops.disconnect')}
          </Button>
        </Popconfirm>
      ),
    },
  ];

  return (
    <Row gutter={[16, 16]}>
      <Col xs={24} xl={14}>
        <Card
          title={t('pages.tools.ops.dailyTitle')}
          extra={
            <Space>
              <InputNumber
                value={days}
                min={1}
                max={366}
                onChange={(v) => setDays(v ?? 30)}
                style={{ width: 90 }}
                aria-label={t('pages.tools.ops.days')}
              />
              <Button
                loading={statsBusy}
                onClick={() => {
                  setStatsBusy(true);
                  void loadStats(days);
                }}
              >
                {t('refresh')}
              </Button>
              <Button icon={<DownloadOutlined aria-hidden />} onClick={downloadCsv}>
                CSV
              </Button>
            </Space>
          }
        >
          {stats && stats.days.length > 0 ? (
            <div
              style={{
                display: 'flex',
                alignItems: 'flex-end',
                gap: 2,
                height: 160,
                direction: 'ltr',
              }}
            >
              {stats.days.map((d) => (
                <div
                  key={d.date}
                  title={`${d.date} · ↑ ${SizeFormatter.sizeFormat(d.up)} · ↓ ${SizeFormatter.sizeFormat(d.down)}`}
                  style={{
                    flex: 1,
                    minWidth: 3,
                    display: 'flex',
                    flexDirection: 'column',
                    justifyContent: 'flex-end',
                    height: '100%',
                  }}
                >
                  <div
                    style={{
                      height: `${Math.max(1, (d.up / maxTotal) * 100)}%`,
                      background: 'var(--ant-color-success)',
                      borderRadius: '2px 2px 0 0',
                    }}
                  />
                  <div
                    style={{
                      height: `${Math.max(1, (d.down / maxTotal) * 100)}%`,
                      background: 'var(--ant-color-primary)',
                    }}
                  />
                </div>
              ))}
            </div>
          ) : (
            <div style={{ opacity: 0.65 }}>{t('noData')}</div>
          )}
          <Space style={{ marginTop: 8 }}>
            <Tag color="green">{t('pages.index.upload')}</Tag>
            <Tag color="blue">{t('pages.index.download')}</Tag>
          </Space>
          <Table<DailyTopClient>
            size="small"
            pagination={false}
            rowKey="email"
            columns={topColumns}
            dataSource={stats?.topClients ?? []}
            scroll={{ x: 'max-content' }}
            style={{ marginTop: 16 }}
            locale={{ emptyText: t('noData') }}
          />
        </Card>
      </Col>

      <Col xs={24} xl={10}>
        <Card title={t('pages.tools.ops.presetsTitle')} style={{ marginBottom: 16 }}>
          {presets.map((preset) => (
            <div
              key={preset.name}
              style={{
                display: 'flex',
                gap: 12,
                alignItems: 'center',
                justifyContent: 'space-between',
                padding: '8px 0',
              }}
            >
              <div>
                <div>
                  <strong>
                    {t(`pages.tools.ops.preset_${preset.name}`, { defaultValue: preset.name })}
                  </strong>{' '}
                  {preset.applied && <Tag color="green">{t('pages.tools.ops.applied')}</Tag>}
                </div>
                <div style={{ opacity: 0.65, fontSize: 13 }}>
                  {t(`pages.tools.ops.presetDesc_${preset.name}`, {
                    defaultValue: preset.description,
                  })}
                </div>
              </div>
              <Button
                loading={presetBusy === preset.name}
                danger={preset.applied}
                type={preset.applied ? 'default' : 'primary'}
                onClick={() => togglePreset(preset)}
              >
                {preset.applied ? t('remove') : t('pages.tools.ops.apply')}
              </Button>
            </div>
          ))}
        </Card>

        <Card
          title={t('pages.tools.ops.liveTitle')}
          extra={
            <Space>
              {live && <Tag>{live.source}</Tag>}
              <Button
                loading={liveBusy}
                onClick={() => {
                  setLiveBusy(true);
                  void loadLive();
                }}
              >
                {t('refresh')}
              </Button>
            </Space>
          }
        >
          <Table<LiveConnection>
            size="small"
            pagination={false}
            loading={liveBusy}
            rowKey="email"
            columns={liveColumns}
            dataSource={live?.connections ?? []}
            scroll={{ x: 'max-content' }}
            locale={{ emptyText: t('pages.tools.ops.liveEmpty') }}
          />
        </Card>
      </Col>
    </Row>
  );
}
