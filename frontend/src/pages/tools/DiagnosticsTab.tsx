import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Alert,
  Button,
  Card,
  Col,
  Descriptions,
  Input,
  InputNumber,
  Row,
  Select,
  Space,
  Switch,
  Table,
  Tag,
} from 'antd';
import type { ColumnsType } from 'antd/es/table';

import { HttpUtil } from '@/utils';
import { JSON_HEADERS } from './api';

interface HealthIssue {
  code: string;
  severity: string;
  inboundId?: number;
  hostId?: number;
  params?: Record<string, string>;
}

interface HealthInbound {
  inboundId: number;
  remark: string;
  protocol: string;
  port: number;
  enable: boolean;
  listening: string;
  hostCount: number;
}

interface HealthResult {
  checkedAt: string;
  xrayRunning: boolean;
  issues: HealthIssue[];
  inbounds: HealthInbound[];
  sub: { enabled: boolean; port: number; listening: string; uriBase: string; httpStatus?: number };
  summary: Record<string, number>;
}

interface Throughput {
  direction: string;
  mbps: number;
  error?: string;
}

interface InboundLatency {
  rank: number;
  inboundId: number;
  remark: string;
  protocol: string;
  address: string;
  port: number;
  reachable: boolean;
  tcpLatencyMs?: number;
  tlsHandshakeMs?: number;
  errorCode?: string;
}

interface SpeedResult {
  checkedAt: string;
  server?: Throughput[];
  inbounds: InboundLatency[];
}

interface PublicIP {
  ip: string;
  source: string;
  fromCache: boolean;
  checkedAt: string;
}

interface DNSResult {
  domain: string;
  recordsA: string[];
  recordsAAAA: string[];
  publicIp: string;
  matches: boolean;
  verdict: string;
  error?: string;
}

interface PortResult {
  port: number;
  protocol: string;
  listeningLocal: string;
  publicIp?: string;
  reachableViaPublicIp: boolean | null;
  verdict: string;
}

const SEVERITY_COLOR: Record<string, string> = { error: 'red', warning: 'orange', info: 'blue' };
const LISTEN_COLOR: Record<string, string> = {
  yes: 'green',
  no: 'red',
  partial: 'orange',
  unknown: 'default',
  skipped: 'default',
};

export default function DiagnosticsTab() {
  const { t } = useTranslation();
  const [health, setHealth] = useState<HealthResult | null>(null);
  const [healthBusy, setHealthBusy] = useState(false);
  const [speed, setSpeed] = useState<SpeedResult | null>(null);
  const [speedBusy, setSpeedBusy] = useState(false);
  const [throughput, setThroughput] = useState(true);
  const [publicIp, setPublicIp] = useState<PublicIP | null>(null);
  const [ipBusy, setIpBusy] = useState(false);
  const [dnsDomain, setDnsDomain] = useState('');
  const [dns, setDns] = useState<DNSResult | null>(null);
  const [dnsBusy, setDnsBusy] = useState(false);
  const [port, setPort] = useState<number>(443);
  const [protocol, setProtocol] = useState('tcp');
  const [portResult, setPortResult] = useState<PortResult | null>(null);
  const [portBusy, setPortBusy] = useState(false);

  async function runHealth() {
    setHealthBusy(true);
    try {
      const msg = await HttpUtil.get<HealthResult>('/panel/api/diagnostics/health', undefined, {
        silentSuccess: true,
      });
      if (msg?.success && msg.obj) setHealth(msg.obj);
    } finally {
      setHealthBusy(false);
    }
  }

  async function runSpeed() {
    setSpeedBusy(true);
    try {
      const msg = await HttpUtil.post<SpeedResult>(
        '/panel/api/diagnostics/speedTest',
        { throughput },
        { ...JSON_HEADERS, silentSuccess: true },
      );
      if (msg?.success && msg.obj) setSpeed(msg.obj);
    } finally {
      setSpeedBusy(false);
    }
  }

  async function runPublicIp(force: boolean) {
    setIpBusy(true);
    try {
      const msg = await HttpUtil.get<PublicIP>(
        '/panel/api/diagnostics/publicIp',
        { force: force ? 'true' : 'false' },
        { silentSuccess: true },
      );
      if (msg?.success && msg.obj) setPublicIp(msg.obj);
    } finally {
      setIpBusy(false);
    }
  }

  async function runDns() {
    setDnsBusy(true);
    try {
      const msg = await HttpUtil.post<DNSResult>(
        '/panel/api/diagnostics/dnsCheck',
        { domain: dnsDomain.trim() },
        { ...JSON_HEADERS, silentSuccess: true },
      );
      if (msg?.success && msg.obj) setDns(msg.obj);
    } finally {
      setDnsBusy(false);
    }
  }

  async function runPort() {
    setPortBusy(true);
    try {
      const msg = await HttpUtil.post<PortResult>(
        '/panel/api/diagnostics/portCheck',
        { port, protocol },
        { ...JSON_HEADERS, silentSuccess: true },
      );
      if (msg?.success && msg.obj) setPortResult(msg.obj);
    } finally {
      setPortBusy(false);
    }
  }

  const issueColumns: ColumnsType<HealthIssue> = [
    {
      title: t('pages.tools.diag.severity'),
      dataIndex: 'severity',
      width: 110,
      render: (sev: string) => (
        <Tag color={SEVERITY_COLOR[sev] || 'default'}>
          {t(`pages.tools.diag.severity_${sev}`, { defaultValue: sev })}
        </Tag>
      ),
    },
    {
      title: t('pages.tools.diag.issue'),
      render: (_, row) => (
        <span>
          {t(`pages.tools.diag.issue_${row.code}`, { defaultValue: row.code, ...row.params })}
          {row.params && Object.keys(row.params).length > 0 && (
            <span style={{ opacity: 0.65 }}>
              {' '}
              (
              {Object.entries(row.params)
                .map(([k, v]) => `${k}=${v}`)
                .join(', ')}
              )
            </span>
          )}
        </span>
      ),
    },
  ];

  const inboundColumns: ColumnsType<HealthInbound> = [
    { title: t('remark'), dataIndex: 'remark' },
    { title: t('protocol'), dataIndex: 'protocol', width: 110 },
    { title: t('pages.tools.diag.port'), dataIndex: 'port', width: 90 },
    {
      title: t('enable'),
      dataIndex: 'enable',
      width: 100,
      render: (v: boolean) => (
        <Tag color={v ? 'green' : 'default'}>{v ? t('enabled') : t('disabled')}</Tag>
      ),
    },
    {
      title: t('pages.tools.diag.listening'),
      dataIndex: 'listening',
      width: 130,
      render: (v: string) => (
        <Tag color={LISTEN_COLOR[v] || 'default'}>
          {t(`pages.tools.diag.listening_${v}`, { defaultValue: v })}
        </Tag>
      ),
    },
    { title: t('pages.tools.diag.hosts'), dataIndex: 'hostCount', width: 90 },
  ];

  const speedColumns: ColumnsType<InboundLatency> = [
    { title: '#', dataIndex: 'rank', width: 50 },
    { title: t('remark'), dataIndex: 'remark' },
    { title: t('protocol'), dataIndex: 'protocol', width: 110 },
    {
      title: t('pages.tools.diag.address'),
      render: (_, row) => `${row.address}:${row.port}`,
    },
    {
      title: t('pages.tools.diag.tcpLatency'),
      width: 130,
      render: (_, row) =>
        row.reachable ? (
          `${row.tcpLatencyMs ?? '—'} ms`
        ) : (
          <Tag color="red">
            {t(`pages.tools.diag.speedError_${row.errorCode}`, {
              defaultValue: row.errorCode || '—',
            })}
          </Tag>
        ),
    },
    {
      title: t('pages.tools.diag.tlsHandshake'),
      width: 130,
      render: (_, row) => (row.tlsHandshakeMs ? `${row.tlsHandshakeMs} ms` : '—'),
    },
  ];

  return (
    <Row gutter={[16, 16]}>
      <Col xs={24} xl={14}>
        <Card
          title={t('pages.tools.diag.healthTitle')}
          extra={
            <Button type="primary" loading={healthBusy} onClick={runHealth}>
              {t('pages.tools.diag.runHealth')}
            </Button>
          }
        >
          {!health ? (
            <Alert type="info" showIcon title={t('pages.tools.diag.healthHint')} />
          ) : (
            <>
              <Space wrap style={{ marginBottom: 12 }}>
                <Tag color={health.xrayRunning ? 'green' : 'red'}>
                  {t('pages.tools.diag.xray')}: {health.xrayRunning ? t('online') : t('offline')}
                </Tag>
                <Tag color="red">
                  {t('pages.tools.diag.severity_error')}: {health.summary.error ?? 0}
                </Tag>
                <Tag color="orange">
                  {t('pages.tools.diag.severity_warning')}: {health.summary.warning ?? 0}
                </Tag>
                <Tag color="blue">
                  {t('pages.tools.diag.severity_info')}: {health.summary.info ?? 0}
                </Tag>
                <Tag>
                  {t('subscription.tabLinks')}: {health.sub.listening}
                  {health.sub.httpStatus ? ` · HTTP ${health.sub.httpStatus}` : ''}
                </Tag>
              </Space>
              {health.issues.length === 0 ? (
                <Alert type="success" showIcon title={t('pages.tools.diag.noIssues')} />
              ) : (
                <Table<HealthIssue>
                  size="small"
                  pagination={false}
                  rowKey={(_, i) => String(i)}
                  columns={issueColumns}
                  dataSource={health.issues}
                  scroll={{ x: 'max-content' }}
                />
              )}
              <Table<HealthInbound>
                size="small"
                pagination={false}
                rowKey="inboundId"
                columns={inboundColumns}
                dataSource={health.inbounds}
                scroll={{ x: 'max-content' }}
                style={{ marginTop: 16 }}
              />
            </>
          )}
        </Card>
      </Col>

      <Col xs={24} xl={10}>
        <Card title={t('pages.tools.diag.publicIpTitle')} style={{ marginBottom: 16 }}>
          <Space wrap>
            <Button loading={ipBusy} onClick={() => runPublicIp(false)}>
              {t('pages.tools.diag.publicIpCheck')}
            </Button>
            <Button loading={ipBusy} onClick={() => runPublicIp(true)}>
              {t('refresh')}
            </Button>
            {publicIp && (
              <span>
                <strong dir="ltr">{publicIp.ip}</strong> <Tag>{publicIp.source}</Tag>
                {publicIp.fromCache && <Tag>{t('pages.tools.diag.fromCache')}</Tag>}
              </span>
            )}
          </Space>
        </Card>

        <Card title={t('pages.tools.diag.dnsTitle')} style={{ marginBottom: 16 }}>
          <Space.Compact style={{ width: '100%' }}>
            <Input
              aria-label={t('pages.tools.diag.dnsTitle')}
              value={dnsDomain}
              placeholder="panel.example.com"
              onChange={(e) => setDnsDomain(e.target.value)}
              onPressEnter={runDns}
            />
            <Button type="primary" loading={dnsBusy} disabled={!dnsDomain.trim()} onClick={runDns}>
              {t('check')}
            </Button>
          </Space.Compact>
          {dns && (
            <Descriptions size="small" column={1} style={{ marginTop: 12 }}>
              <Descriptions.Item label={t('pages.tools.diag.dnsVerdict')}>
                <Tag color={dns.matches ? 'green' : 'orange'}>
                  {t(`pages.tools.diag.dnsVerdict_${dns.verdict}`, { defaultValue: dns.verdict })}
                </Tag>
              </Descriptions.Item>
              <Descriptions.Item label="A">{dns.recordsA.join(', ') || '—'}</Descriptions.Item>
              <Descriptions.Item label="AAAA">
                {dns.recordsAAAA.join(', ') || '—'}
              </Descriptions.Item>
              <Descriptions.Item label={t('pages.tools.diag.publicIpTitle')}>
                {dns.publicIp || '—'}
              </Descriptions.Item>
              {dns.error && (
                <Descriptions.Item label={t('pages.tools.diag.error')}>
                  {dns.error}
                </Descriptions.Item>
              )}
            </Descriptions>
          )}
        </Card>

        <Card title={t('pages.tools.diag.portTitle')}>
          <Space wrap>
            <InputNumber
              aria-label={t('pages.tools.diag.port')}
              value={port}
              min={1}
              max={65535}
              onChange={(v) => setPort(v ?? 443)}
              style={{ width: 120 }}
            />
            <Select
              aria-label={t('protocol')}
              value={protocol}
              onChange={setProtocol}
              options={[
                { value: 'tcp', label: 'TCP' },
                { value: 'udp', label: 'UDP' },
              ]}
            />
            <Button type="primary" loading={portBusy} onClick={runPort}>
              {t('check')}
            </Button>
          </Space>
          {portResult && (
            <Descriptions size="small" column={1} style={{ marginTop: 12 }}>
              <Descriptions.Item label={t('pages.tools.diag.portVerdict')}>
                <Tag>
                  {t(`pages.tools.diag.portVerdict_${portResult.verdict}`, {
                    defaultValue: portResult.verdict,
                  })}
                </Tag>
              </Descriptions.Item>
              <Descriptions.Item label={t('pages.tools.diag.listeningLocal')}>
                {t(`pages.tools.diag.listening_${portResult.listeningLocal}`, {
                  defaultValue: portResult.listeningLocal,
                })}
              </Descriptions.Item>
              <Descriptions.Item label={t('pages.tools.diag.reachablePublic')}>
                {portResult.reachableViaPublicIp === null
                  ? t('pages.tools.diag.unknown')
                  : portResult.reachableViaPublicIp
                    ? t('pages.tools.diag.yes')
                    : t('pages.tools.diag.no')}
              </Descriptions.Item>
            </Descriptions>
          )}
        </Card>
      </Col>

      <Col span={24}>
        <Card
          title={t('pages.tools.diag.speedTitle')}
          extra={
            <Space>
              <span>{t('pages.tools.diag.throughput')}</span>
              <Switch
                checked={throughput}
                onChange={setThroughput}
                aria-label={t('pages.tools.diag.throughput')}
              />
              <Button type="primary" loading={speedBusy} onClick={runSpeed}>
                {t('pages.tools.diag.runSpeed')}
              </Button>
            </Space>
          }
        >
          {!speed ? (
            <Alert type="info" showIcon title={t('pages.tools.diag.speedHint')} />
          ) : (
            <>
              {speed.server && speed.server.length > 0 && (
                <Space wrap style={{ marginBottom: 12 }}>
                  {speed.server.map((s) => (
                    <Tag key={s.direction} color={s.error ? 'red' : 'green'}>
                      {t(`pages.tools.diag.direction_${s.direction}`, {
                        defaultValue: s.direction,
                      })}
                      : {s.error || `${s.mbps.toFixed(1)} Mbps`}
                    </Tag>
                  ))}
                </Space>
              )}
              <Table<InboundLatency>
                size="small"
                pagination={false}
                rowKey="inboundId"
                columns={speedColumns}
                dataSource={speed.inbounds}
                scroll={{ x: 'max-content' }}
              />
            </>
          )}
        </Card>
      </Col>
    </Row>
  );
}
