import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useSearchParams } from 'react-router';
import { useTranslation } from 'react-i18next';
import {
  Button,
  Card,
  Col,
  ConfigProvider,
  Layout,
  Modal,
  Result,
  Row,
  Spin,
  Input,
  Statistic,
  Tag,
  Typography,
  message,
} from 'antd';
import { AimOutlined, CheckCircleOutlined, GlobalOutlined, StopOutlined } from '@ant-design/icons';

import { HttpUtil } from '@/utils';
import { useTheme } from '@/hooks/useTheme';
import { useMediaQuery } from '@/hooks/useMediaQuery';
import { useHostsQuery, type HostRecord } from '@/api/queries/useHostsQuery';
import { useHostMutations } from '@/api/queries/useHostMutations';
import { useInboundOptions } from '@/api/queries/useInboundOptions';
import AppSidebar from '@/layouts/AppSidebar';
import { setMessageInstance } from '@/utils/messageBus';
import type { BulkAddHostValues } from '@/schemas/api/host';
import HostList, { sortHosts } from './HostList';
import HostFormModal from './HostFormModal';

export default function HostsPage() {
  const { t } = useTranslation();
  const { isDark, isUltra, antdThemeConfig } = useTheme();
  const { isMobile } = useMediaQuery();
  const [modal, modalContextHolder] = Modal.useModal();
  const [messageApi, messageContextHolder] = message.useMessage();
  useEffect(() => {
    setMessageInstance(messageApi);
  }, [messageApi]);

  const { hosts, loading, fetched, fetchError, refetch } = useHostsQuery();
  const {
    bulkCreate,
    update,
    remove,
    setEnable,
    reorder,
    bulkSetEnable,
    bulkDel,
    replaceAllAddress,
  } = useHostMutations();
  const { data: inboundOptions = [] } = useInboundOptions();

  const [formOpen, setFormOpen] = useState(false);
  const [formMode, setFormMode] = useState<'add' | 'edit'>('add');
  const [formHost, setFormHost] = useState<HostRecord | null>(null);
  const [selectedGroupIds, setSelectedGroupIds] = useState<string[]>([]);
  const [addrOpen, setAddrOpen] = useState(false);
  const [addrValue, setAddrValue] = useState('');
  const [addrSaving, setAddrSaving] = useState(false);
  const [addrDetecting, setAddrDetecting] = useState(false);
  const [addrSource, setAddrSource] = useState('');
  const [searchParams, setSearchParams] = useSearchParams();
  const searchQuery = (searchParams.get('search') || '').trim().toLowerCase();
  const [pendingOrder, setPendingOrder] = useState<string[] | null>(null);
  const savingOrder = useRef(false);
  const visibleHosts = useMemo(() => {
    const ordered = pendingOrder
      ? hosts.map((h) => ({ ...h, sortOrder: pendingOrder.indexOf(h.groupId) }))
      : hosts;
    // Landing filter from the sidebar global search (?search=).
    if (!searchQuery) return ordered;
    return ordered.filter(
      (h) =>
        (h.remark || '').toLowerCase().includes(searchQuery) ||
        (h.hosts ?? []).some((a) => a.toLowerCase().includes(searchQuery)),
    );
  }, [hosts, pendingOrder, searchQuery]);

  const onReorder = useCallback(
    async (groupIds: string[]) => {
      const current = sortHosts(hosts).map((h) => h.groupId);
      if (savingOrder.current || current.every((id, i) => id === groupIds[i])) return;
      savingOrder.current = true;
      setPendingOrder(groupIds);
      try {
        const msg = await reorder(groupIds);
        if (msg?.success) messageApi.success(t('pages.hosts.toasts.update'));
        else messageApi.error(msg?.msg || t('somethingWentWrong'));
      } catch {
        messageApi.error(t('somethingWentWrong'));
      } finally {
        savingOrder.current = false;
        setPendingOrder(null);
      }
    },
    [hosts, reorder, messageApi, t],
  );

  const onAdd = useCallback(() => {
    setFormMode('add');
    setFormHost(null);
    setFormOpen(true);
  }, []);

  const onEdit = useCallback((host: HostRecord) => {
    setFormMode('edit');
    setFormHost({ ...host });
    setFormOpen(true);
  }, []);

  const onSave = useCallback(
    async (payload: BulkAddHostValues) => {
      if (formMode === 'edit' && formHost?.groupId) {
        return update(formHost.groupId, payload);
      }
      return bulkCreate(payload);
    },
    [formMode, formHost, update, bulkCreate],
  );

  const onDelete = useCallback(
    (host: HostRecord) => {
      modal.confirm({
        title: t('pages.hosts.deleteConfirmTitle', { name: host.remark }),
        okText: t('delete'),
        okType: 'danger',
        cancelText: t('cancel'),
        onOk: async () => {
          const msg = await remove(host.groupId);
          if (msg?.success) messageApi.success(t('pages.hosts.toasts.delete'));
        },
      });
    },
    [modal, t, remove, messageApi],
  );

  const onToggleEnable = useCallback(
    async (host: HostRecord, next: boolean) => {
      await setEnable(host.groupId, next);
    },
    [setEnable],
  );

  const onMove = useCallback(
    async (host: HostRecord, dir: 'up' | 'down') => {
      const sorted = sortHosts(hosts);
      const idx = sorted.findIndex((h) => h.groupId === host.groupId);
      const swapWith = dir === 'up' ? idx - 1 : idx + 1;
      if (idx < 0 || swapWith < 0 || swapWith >= sorted.length) return;
      const groupIds = sorted.map((h) => h.groupId);
      [groupIds[idx], groupIds[swapWith]] = [groupIds[swapWith], groupIds[idx]];
      await onReorder(groupIds);
    },
    [hosts, onReorder],
  );

  const onBulkEnable = useCallback(
    async (enable: boolean) => {
      if (selectedGroupIds.length === 0) return;
      const msg = await bulkSetEnable(selectedGroupIds, enable);
      if (msg?.success) setSelectedGroupIds([]);
    },
    [selectedGroupIds, bulkSetEnable],
  );

  const onBulkDelete = useCallback(() => {
    if (selectedGroupIds.length === 0) return;
    modal.confirm({
      title: t('pages.hosts.bulkDeleteConfirm', { count: selectedGroupIds.length }),
      okText: t('delete'),
      okType: 'danger',
      cancelText: t('cancel'),
      onOk: async () => {
        const msg = await bulkDel(selectedGroupIds);
        if (msg?.success) {
          messageApi.success(t('pages.hosts.toasts.delete'));
          setSelectedGroupIds([]);
        }
      },
    });
  }, [selectedGroupIds, modal, t, bulkDel, messageApi]);

  const onDetectPublicIp = useCallback(async () => {
    setAddrDetecting(true);
    try {
      const msg = await HttpUtil.get<{ ip?: string; source?: string }>(
        '/panel/api/diagnostics/publicIp?force=true',
        undefined,
        { silent: true },
      );
      if (msg?.success && msg.obj?.ip) {
        setAddrValue(msg.obj.ip);
        setAddrSource(msg.obj.source || '');
      } else {
        messageApi.error(msg?.msg || t('pages.hosts.detectPublicIpFailed'));
      }
    } catch {
      messageApi.error(t('pages.hosts.detectPublicIpFailed'));
    } finally {
      setAddrDetecting(false);
    }
  }, [messageApi, t]);

  const onReplaceAllAddress = useCallback(async () => {
    const address = addrValue.trim();
    if (!address) return;
    setAddrSaving(true);
    try {
      const msg = await replaceAllAddress(address);
      if (msg?.success) {
        const count = (msg.obj as { hosts?: number } | undefined)?.hosts ?? 0;
        messageApi.success(t('pages.hosts.replaceAllAddressDone', { count }));
        setAddrOpen(false);
        setAddrValue('');
        setAddrSource('');
      } else {
        messageApi.error(msg?.msg || t('somethingWentWrong'));
      }
    } catch {
      messageApi.error(t('somethingWentWrong'));
    } finally {
      setAddrSaving(false);
    }
  }, [addrValue, replaceAllAddress, messageApi, t]);

  const summary = useMemo(() => {
    const total = hosts.length;
    const enabled = hosts.filter((h) => !h.isDisabled).length;
    return { total, enabled, disabled: total - enabled };
  }, [hosts]);

  const pageClass = useMemo(() => {
    const classes = ['hosts-page'];
    if (isDark) classes.push('is-dark');
    if (isUltra) classes.push('is-ultra');
    return classes.join(' ');
  }, [isDark, isUltra]);

  return (
    <ConfigProvider theme={antdThemeConfig}>
      {messageContextHolder}
      {modalContextHolder}
      <Layout className={pageClass}>
        <AppSidebar />
        <Layout className="content-shell">
          <Layout.Content id="content-layout" className="content-area">
            <Spin spinning={!fetched} delay={200} size="large">
              {!fetched ? (
                <div className="loading-spacer" />
              ) : fetchError ? (
                <Result
                  status="error"
                  title={t('somethingWentWrong')}
                  subTitle={fetchError}
                  extra={
                    <Button type="primary" loading={loading} onClick={() => refetch()}>
                      {t('refresh')}
                    </Button>
                  }
                />
              ) : (
                <Row gutter={[isMobile ? 8 : 16, isMobile ? 8 : 12]}>
                  <Col span={24}>
                    <Card size="small" hoverable className="summary-card">
                      <Row gutter={[16, 12]}>
                        <Col xs={8} sm={8} md={8}>
                          <Statistic
                            title={t('pages.hosts.summary.total')}
                            value={String(summary.total)}
                            prefix={<GlobalOutlined aria-hidden />}
                          />
                        </Col>
                        <Col xs={8} sm={8} md={8}>
                          <Statistic
                            title={t('pages.hosts.summary.enabled')}
                            value={String(summary.enabled)}
                            prefix={
                              <CheckCircleOutlined
                                aria-hidden
                                style={{ color: 'var(--ant-color-success)' }}
                              />
                            }
                          />
                        </Col>
                        <Col xs={8} sm={8} md={8}>
                          <Statistic
                            title={t('pages.hosts.summary.disabled')}
                            value={String(summary.disabled)}
                            prefix={
                              <StopOutlined
                                aria-hidden
                                style={{ color: 'var(--ant-color-text-quaternary)' }}
                              />
                            }
                          />
                        </Col>
                      </Row>
                    </Card>
                  </Col>

                  {searchQuery && (
                    <Col span={24}>
                      <Tag
                        color="blue"
                        closable
                        onClose={() => setSearchParams({}, { replace: true })}
                      >
                        {searchParams.get('search')}
                      </Tag>
                    </Col>
                  )}

                  <Col span={24}>
                    <HostList
                      hosts={visibleHosts}
                      inboundOptions={inboundOptions}
                      loading={loading}
                      isMobile={isMobile}
                      selectedGroupIds={selectedGroupIds}
                      onSelectionChange={setSelectedGroupIds}
                      onAdd={onAdd}
                      onEdit={onEdit}
                      onDelete={onDelete}
                      onToggleEnable={onToggleEnable}
                      onMove={onMove}
                      onReorder={onReorder}
                      reordering={pendingOrder !== null}
                      onBulkEnable={onBulkEnable}
                      onBulkDelete={onBulkDelete}
                      onReplaceAllAddress={() => setAddrOpen(true)}
                    />
                  </Col>
                </Row>
              )}
            </Spin>
          </Layout.Content>
        </Layout>

        <Modal
          open={addrOpen}
          title={t('pages.hosts.replaceAllAddressTitle')}
          okText={t('pages.hosts.replaceAllAddress')}
          cancelText={t('cancel')}
          confirmLoading={addrSaving}
          okButtonProps={{ disabled: !addrValue.trim() }}
          onOk={onReplaceAllAddress}
          onCancel={() => {
            setAddrOpen(false);
            setAddrSource('');
          }}
        >
          <p>{t('pages.hosts.replaceAllAddressHint')}</p>
          <Input
            value={addrValue}
            onChange={(e) => {
              setAddrValue(e.target.value);
              setAddrSource('');
            }}
            onPressEnter={onReplaceAllAddress}
            placeholder={t('pages.hosts.replaceAllAddressPlaceholder')}
            aria-label={t('pages.hosts.replaceAllAddressTitle')}
            dir="ltr"
            autoFocus
          />
          <div
            style={{
              display: 'flex',
              alignItems: 'center',
              gap: 8,
              marginTop: 12,
              flexWrap: 'wrap',
            }}
          >
            <Button
              icon={<AimOutlined aria-hidden />}
              loading={addrDetecting}
              onClick={onDetectPublicIp}
            >
              {t('pages.hosts.detectPublicIp')}
            </Button>
            {addrSource && (
              <Typography.Text type="secondary">
                {t('pages.hosts.publicIpSourceLabel')}: <span dir="ltr">{addrSource}</span>
              </Typography.Text>
            )}
          </div>
        </Modal>

        <HostFormModal
          open={formOpen}
          mode={formMode}
          host={formHost}
          inboundOptions={inboundOptions}
          existingHosts={hosts}
          save={onSave}
          onOpenChange={setFormOpen}
        />
      </Layout>
    </ConfigProvider>
  );
}
