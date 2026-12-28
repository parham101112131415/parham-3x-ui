import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Alert, Button, Checkbox, Input, Modal, Popconfirm, Space, Switch, Tag } from 'antd';
import { DownloadOutlined, GithubOutlined, UploadOutlined } from '@ant-design/icons';

import { HttpUtil, PromiseUtil, SizeFormatter } from '@/utils';
import { getMessage } from '@/utils/messageBus';
import './BackupModal.css';

interface RestorePoint {
  id: string;
  createdAt: number;
  size: number;
  reason: string;
  kind: string;
}

interface MergeReport {
  inboundsCreated: number;
  inboundsMatched: number;
  clientsCreated: number;
  clientsSkipped: number;
  attachments: number;
  hostsCreated: number;
  hostsSkipped: number;
  rolledBack?: boolean;
  notes?: string[];
}

interface BusyEvent {
  busy: boolean;
  tip?: string;
}

interface BackupModalProps {
  open: boolean;
  basePath: string;
  onClose: () => void;
  onBusy: (e: BusyEvent) => void;
}

export default function BackupModal({
  open,
  basePath: _basePath,
  onClose,
  onBusy,
}: BackupModalProps) {
  const { t } = useTranslation();
  const isPostgres = window.X_UI_DB_TYPE === 'postgres';
  const [keepHostSettings, setKeepHostSettings] = useState(true);
  const [importPassword, setImportPassword] = useState('');
  const [restorePoints, setRestorePoints] = useState<RestorePoint[]>([]);
  const [restoreReason, setRestoreReason] = useState('');
  const [bundleRewriteAddress, setBundleRewriteAddress] = useState('');
  const [bundleRewriteToPublicIP, setBundleRewriteToPublicIP] = useState(false);
  const [mergePassword, setMergePassword] = useState('');
  const [mergeReport, setMergeReport] = useState<MergeReport | null>(null);
  const [exportPassword, setExportPassword] = useState('');
  const [allSettings, setAllSettings] = useState<Record<string, unknown> | null>(null);
  const [ghHasToken, setGhHasToken] = useState(false);
  const [gh, setGh] = useState({
    ghBackupEnable: false,
    ghBackupToken: '',
    ghBackupRepo: '',
    ghBackupFile: '',
  });

  useEffect(() => {
    if (!open) return;
    let cancelled = false;
    (async () => {
      const msg = await HttpUtil.post('/panel/api/setting/all', undefined, { silent: true });
      const obj = (msg?.obj ?? {}) as Record<string, unknown>;
      if (cancelled) return;
      setAllSettings(obj);
      setGhHasToken(!!obj.hasGhBackupToken);
      const rp = await HttpUtil.get<RestorePoint[]>('/panel/api/server/restorePoints', undefined, {
        silent: true,
      });
      if (!cancelled && rp?.success && Array.isArray(rp.obj)) setRestorePoints(rp.obj);
      setGh({
        ghBackupEnable: !!obj.ghBackupEnable,
        ghBackupToken: '',
        ghBackupRepo: typeof obj.ghBackupRepo === 'string' ? obj.ghBackupRepo : '',
        ghBackupFile: typeof obj.ghBackupFile === 'string' ? obj.ghBackupFile : '',
      });
    })();
    return () => {
      cancelled = true;
    };
  }, [open]);

  async function saveGh() {
    if (!allSettings) return;
    const payload: Record<string, unknown> = { ...allSettings, ...gh };
    for (const key of Object.keys(payload)) {
      if (key.startsWith('has')) delete payload[key];
    }
    const msg = await HttpUtil.post('/panel/api/setting/update', payload);
    if (msg?.success && gh.ghBackupToken) setGhHasToken(true);
  }

  async function runGhBackup() {
    await HttpUtil.post('/panel/api/server/ghBackupRun');
  }

  async function importGh() {
    onClose();
    onBusy({ busy: true, tip: `${t('pages.index.ghBackupImport')}…` });
    const msg = await HttpUtil.post('/panel/api/server/ghBackupImport');
    if (!msg?.success) {
      onBusy({ busy: false });
      return;
    }
    onBusy({ busy: true, tip: `${t('pages.settings.restartPanel')}…` });
    await PromiseUtil.sleep(5000);
    window.location.reload();
  }

  function exportDb() {
    window.location.href = (window.X_UI_BASE_PATH || '') + 'panel/api/server/getDb';
  }

  function exportMigration() {
    window.location.href = (window.X_UI_BASE_PATH || '') + 'panel/api/server/getMigration';
  }

  function importDb() {
    const fileInput = document.createElement('input');
    fileInput.type = 'file';
    fileInput.accept = '.dump,.db,.enc';
    fileInput.addEventListener('change', async (e) => {
      const dbFile = (e.target as HTMLInputElement).files?.[0];
      if (!dbFile) return;

      const formData = new FormData();
      formData.append('db', dbFile);
      formData.append('keepHostSettings', String(keepHostSettings));
      if (importPassword) formData.append('password', importPassword);

      onClose();
      onBusy({ busy: true, tip: `${t('pages.index.importDatabase')}…` });

      const upload = await HttpUtil.post('/panel/api/server/importDB', formData, {
        headers: { 'Content-Type': 'multipart/form-data' },
      });
      if (!upload?.success) {
        onBusy({ busy: false });
        return;
      }

      // importDB schedules the panel restart server-side; wait it out, then reload.
      onBusy({ busy: true, tip: `${t('pages.settings.restartPanel')}…` });
      await PromiseUtil.sleep(5000);
      window.location.reload();
    });
    fileInput.click();
  }

  async function refreshRestorePoints() {
    const rp = await HttpUtil.get<RestorePoint[]>('/panel/api/server/restorePoints', undefined, {
      silent: true,
    });
    if (rp?.success && Array.isArray(rp.obj)) setRestorePoints(rp.obj);
  }

  async function createRestorePoint() {
    const msg = await HttpUtil.post('/panel/api/server/restorePoints', {
      reason: restoreReason.trim(),
    });
    if (msg?.success) {
      setRestoreReason('');
      await refreshRestorePoints();
    }
  }

  async function rollbackRestorePoint(id: string) {
    onClose();
    onBusy({ busy: true, tip: `${t('pages.index.restorePointRollback')}…` });
    const msg = await HttpUtil.post(`/panel/api/server/restorePoints/${id}/rollback`);
    if (!msg?.success) {
      onBusy({ busy: false });
      return;
    }
    // Rollback restarts the panel server-side; wait it out, then reload.
    onBusy({ busy: true, tip: `${t('pages.settings.restartPanel')}…` });
    await PromiseUtil.sleep(5000);
    window.location.reload();
  }

  async function deleteRestorePoint(id: string) {
    const msg = await HttpUtil.post(`/panel/api/server/restorePoints/${id}/delete`);
    if (msg?.success) await refreshRestorePoints();
  }

  function exportBundle() {
    window.location.href = (window.X_UI_BASE_PATH || '') + 'panel/api/server/exportBundle';
  }

  function pickFile(accept: string, onPick: (file: File) => void) {
    const fileInput = document.createElement('input');
    fileInput.type = 'file';
    fileInput.accept = accept;
    fileInput.addEventListener('change', (e) => {
      const file = (e.target as HTMLInputElement).files?.[0];
      if (file) onPick(file);
    });
    fileInput.click();
  }

  function importBundle() {
    pickFile('.zip', async (file) => {
      const formData = new FormData();
      formData.append('db', file);
      formData.append('keepHostSettings', String(keepHostSettings));
      if (bundleRewriteAddress.trim()) {
        formData.append('rewriteAddress', bundleRewriteAddress.trim());
      }
      formData.append('rewriteToPublicIP', String(bundleRewriteToPublicIP));
      onClose();
      onBusy({ busy: true, tip: `${t('pages.index.importBundle')}…` });
      const upload = await HttpUtil.post('/panel/api/server/importBundle', formData, {
        headers: { 'Content-Type': 'multipart/form-data' },
      });
      if (!upload?.success) {
        onBusy({ busy: false });
        return;
      }
      onBusy({ busy: true, tip: `${t('pages.settings.restartPanel')}…` });
      await PromiseUtil.sleep(5000);
      window.location.reload();
    });
  }

  function mergeImport() {
    pickFile('.db,.enc', async (file) => {
      const formData = new FormData();
      formData.append('db', file);
      if (mergePassword) formData.append('password', mergePassword);
      const msg = await HttpUtil.post<MergeReport>('/panel/api/server/mergeImportDB', formData, {
        headers: { 'Content-Type': 'multipart/form-data' },
      });
      if (msg?.obj) setMergeReport(msg.obj);
      if (msg?.success) await refreshRestorePoints();
    });
  }

  async function exportEncrypted() {
    // Binary download: HttpUtil parses bodies as text, so fetch the blob
    // directly (with the CSRF header every mutating panel call needs).
    const base = window.X_UI_BASE_PATH || '';
    let token = document.querySelector('meta[name="csrf-token"]')?.getAttribute('content') || '';
    if (!token) {
      const res = await fetch(`${base}csrf-token`, {
        credentials: 'same-origin',
        headers: { 'X-Requested-With': 'XMLHttpRequest' },
      });
      const json = (await res.json().catch(() => null)) as { obj?: unknown } | null;
      if (typeof json?.obj === 'string') token = json.obj;
    }
    const formData = new FormData();
    formData.append('password', exportPassword);
    const res = await fetch(`${base}panel/api/server/exportEncryptedDb`, {
      method: 'POST',
      credentials: 'same-origin',
      headers: { 'X-Requested-With': 'XMLHttpRequest', 'X-CSRF-Token': token },
      body: formData,
    });
    const contentType = res.headers.get('content-type') || '';
    if (!res.ok || contentType.includes('application/json')) {
      const json = (await res.json().catch(() => null)) as { msg?: string } | null;
      getMessage().error(json?.msg || t('somethingWentWrong'));
      return;
    }
    const disposition = res.headers.get('content-disposition') || '';
    const filename = /filename="?([^";]+)"?/.exec(disposition)?.[1] || 'backup.db.enc';
    const blob = await res.blob();
    const url = URL.createObjectURL(blob);
    const link = document.createElement('a');
    link.href = url;
    link.download = filename;
    link.click();
    URL.revokeObjectURL(url);
  }

  return (
    <Modal
      open={open}
      title={t('pages.index.backupTitle')}
      footer={null}
      onCancel={onClose}
      width={720}
    >
      {isPostgres && (
        <div className="backup-description" style={{ marginBottom: 16 }}>
          {t('pages.index.backupPostgresNote')}
        </div>
      )}
      <div className="backup-list">
        <div className="backup-item">
          <div className="backup-meta">
            <div className="backup-title">{t('pages.index.exportDatabase')}</div>
            <div className="backup-description">
              {isPostgres
                ? t('pages.index.exportDatabasePgDesc')
                : t('pages.index.exportDatabaseDesc')}
            </div>
          </div>
          <Button
            type="primary"
            aria-label={t('pages.index.exportDatabase')}
            onClick={exportDb}
            icon={<DownloadOutlined aria-hidden />}
          />
        </div>

        {isPostgres && (
          <div className="backup-item">
            <div className="backup-meta">
              <div className="backup-title">{t('pages.index.migrationDownload')}</div>
              <div className="backup-description">{t('pages.index.migrationDownloadPgDesc')}</div>
            </div>
            <Button
              type="primary"
              aria-label={t('pages.index.migrationDownload')}
              onClick={exportMigration}
              icon={<DownloadOutlined aria-hidden />}
            />
          </div>
        )}

        <div className="backup-item">
          <div className="backup-meta">
            <div className="backup-title">{t('pages.index.importDatabase')}</div>
            <div className="backup-description">
              {isPostgres
                ? t('pages.index.importDatabasePgDesc')
                : t('pages.index.importDatabaseDesc')}
            </div>
          </div>
          <Button
            type="primary"
            aria-label={t('pages.index.importDatabase')}
            onClick={importDb}
            icon={<UploadOutlined aria-hidden />}
          />
        </div>

        <div className="backup-item">
          <div className="backup-meta">
            <Checkbox
              checked={keepHostSettings}
              onChange={(e) => setKeepHostSettings(e.target.checked)}
            >
              {t('pages.index.importKeepHostSettings')}
            </Checkbox>
            <div className="backup-description">{t('pages.index.importKeepHostSettingsDesc')}</div>
          </div>
        </div>
        <div className="backup-item">
          <div className="backup-meta" style={{ flex: 1 }}>
            <div className="backup-title">{t('pages.index.importPassword')}</div>
            <div className="backup-description">{t('pages.index.importPasswordDesc')}</div>
            <Input.Password
              aria-label={t('pages.index.importPassword')}
              value={importPassword}
              onChange={(e) => setImportPassword(e.target.value)}
              autoComplete="off"
            />
          </div>
        </div>

        <div className="backup-item">
          <div className="backup-meta">
            <div className="backup-title">
              <GithubOutlined aria-hidden /> {t('pages.index.ghBackup')}
            </div>
            <div className="backup-description">{t('pages.index.ghBackupDesc')}</div>
          </div>
          <Switch
            checked={gh.ghBackupEnable}
            onChange={(v) => setGh({ ...gh, ghBackupEnable: v })}
            aria-label={t('pages.index.ghBackupEnable')}
          />
        </div>

        <div className="backup-item">
          <div className="backup-meta" style={{ flex: 1 }}>
            <div className="backup-title">{t('pages.index.ghBackupToken')}</div>
            <Input.Password
              aria-label={t('pages.index.ghBackupToken')}
              value={gh.ghBackupToken}
              onChange={(e) => setGh({ ...gh, ghBackupToken: e.target.value })}
              placeholder={ghHasToken ? '••••••••' : 'ghp_…'}
              autoComplete="off"
            />
          </div>
        </div>

        <div className="backup-item">
          <div className="backup-meta" style={{ flex: 1 }}>
            <div className="backup-title">{t('pages.index.ghBackupRepo')}</div>
            <Input
              aria-label={t('pages.index.ghBackupRepo')}
              value={gh.ghBackupRepo}
              onChange={(e) => setGh({ ...gh, ghBackupRepo: e.target.value })}
              placeholder="owner/repo"
            />
          </div>
        </div>

        <div className="backup-item">
          <div className="backup-meta" style={{ flex: 1 }}>
            <div className="backup-title">{t('pages.index.ghBackupFile')}</div>
            <Input
              aria-label={t('pages.index.ghBackupFile')}
              value={gh.ghBackupFile}
              onChange={(e) => setGh({ ...gh, ghBackupFile: e.target.value })}
              placeholder={t('pages.index.ghBackupFileAuto')}
            />
          </div>
        </div>

        <div className="backup-item">
          <div style={{ display: 'flex', gap: 8, flexWrap: 'wrap' }}>
            <Button onClick={saveGh}>{t('pages.index.ghBackupSave')}</Button>
            <Button type="primary" onClick={runGhBackup}>
              {t('pages.index.ghBackupRunNow')}
            </Button>
            <Popconfirm
              title={t('pages.index.ghBackupImportConfirm')}
              onConfirm={importGh}
              okText={t('pages.index.ghBackupImport')}
            >
              <Button danger>{t('pages.index.ghBackupImport')}</Button>
            </Popconfirm>
          </div>
        </div>

        <div className="backup-item">
          <div className="backup-meta" style={{ flex: 1 }}>
            <div className="backup-title">{t('pages.index.restorePoints')}</div>
            <div className="backup-description">{t('pages.index.restorePointsDesc')}</div>
            {restorePoints.length === 0 ? (
              <div className="backup-description">{t('pages.index.restorePointsEmpty')}</div>
            ) : (
              restorePoints.map((rp) => (
                <div
                  key={rp.id}
                  style={{
                    display: 'flex',
                    gap: 8,
                    alignItems: 'center',
                    flexWrap: 'wrap',
                    marginTop: 6,
                  }}
                >
                  <span>{new Date(rp.createdAt).toLocaleString()}</span>
                  <Tag>{SizeFormatter.sizeFormat(rp.size)}</Tag>
                  {rp.reason && <Tag>{rp.reason}</Tag>}
                  <Popconfirm
                    title={t('pages.index.restorePointRollbackConfirm')}
                    onConfirm={() => rollbackRestorePoint(rp.id)}
                    okText={t('pages.index.restorePointRollback')}
                  >
                    <Button size="small">{t('pages.index.restorePointRollback')}</Button>
                  </Popconfirm>
                  <Popconfirm
                    title={t('pages.index.restorePointDeleteConfirm')}
                    onConfirm={() => deleteRestorePoint(rp.id)}
                    okText={t('delete')}
                  >
                    <Button size="small" danger>
                      {t('delete')}
                    </Button>
                  </Popconfirm>
                </div>
              ))
            )}
            <Space wrap style={{ marginTop: 8 }}>
              <Input
                aria-label={t('pages.index.restorePointReason')}
                value={restoreReason}
                onChange={(e) => setRestoreReason(e.target.value)}
                placeholder={t('pages.index.restorePointReason')}
                style={{ width: 200 }}
              />
              <Button onClick={createRestorePoint}>{t('pages.index.restorePointCreate')}</Button>
            </Space>
          </div>
        </div>

        <div className="backup-item">
          <div className="backup-meta">
            <div className="backup-title">{t('pages.index.exportBundle')}</div>
            <div className="backup-description">{t('pages.index.exportBundleDesc')}</div>
          </div>
          <Button
            type="primary"
            aria-label={t('pages.index.exportBundle')}
            onClick={exportBundle}
            icon={<DownloadOutlined aria-hidden />}
          />
        </div>

        <div className="backup-item">
          <div className="backup-meta" style={{ flex: 1 }}>
            <div className="backup-title">{t('pages.index.importBundle')}</div>
            <div className="backup-description">{t('pages.index.importBundleDesc')}</div>
            <Input
              aria-label={t('pages.index.importBundleRewriteAddress')}
              value={bundleRewriteAddress}
              onChange={(e) => setBundleRewriteAddress(e.target.value)}
              placeholder={t('pages.index.importBundleRewriteAddress')}
              style={{ marginTop: 6 }}
            />
            <Checkbox
              checked={bundleRewriteToPublicIP}
              onChange={(e) => setBundleRewriteToPublicIP(e.target.checked)}
              style={{ marginTop: 6 }}
            >
              {t('pages.index.importBundleRewriteToPublicIP')}
            </Checkbox>
          </div>
          <Button
            type="primary"
            aria-label={t('pages.index.importBundle')}
            onClick={importBundle}
            icon={<UploadOutlined aria-hidden />}
          />
        </div>

        <div className="backup-item">
          <div className="backup-meta" style={{ flex: 1 }}>
            <div className="backup-title">{t('pages.index.mergeImport')}</div>
            <div className="backup-description">{t('pages.index.mergeImportDesc')}</div>
            <Input.Password
              aria-label={t('pages.index.importPassword')}
              value={mergePassword}
              onChange={(e) => setMergePassword(e.target.value)}
              placeholder={t('pages.index.importPassword')}
              autoComplete="off"
              style={{ marginTop: 6 }}
            />
            {mergeReport && (
              <Alert
                type={mergeReport.rolledBack ? 'error' : 'success'}
                showIcon
                style={{ marginTop: 8 }}
                title={t('pages.index.mergeImportResult', {
                  inboundsCreated: mergeReport.inboundsCreated,
                  inboundsMatched: mergeReport.inboundsMatched,
                  clientsCreated: mergeReport.clientsCreated,
                  clientsSkipped: mergeReport.clientsSkipped,
                  hostsCreated: mergeReport.hostsCreated,
                  hostsSkipped: mergeReport.hostsSkipped,
                })}
                description={mergeReport.notes?.join(' · ')}
              />
            )}
          </div>
          <Button
            type="primary"
            aria-label={t('pages.index.mergeImport')}
            onClick={mergeImport}
            icon={<UploadOutlined aria-hidden />}
          />
        </div>

        <div className="backup-item">
          <div className="backup-meta" style={{ flex: 1 }}>
            <div className="backup-title">{t('pages.index.exportEncrypted')}</div>
            <div className="backup-description">{t('pages.index.exportEncryptedDesc')}</div>
            <Input.Password
              aria-label={t('pages.index.exportEncryptedPassword')}
              value={exportPassword}
              onChange={(e) => setExportPassword(e.target.value)}
              placeholder={t('pages.index.exportEncryptedPassword')}
              autoComplete="new-password"
              style={{ marginTop: 6 }}
            />
          </div>
          <Button
            type="primary"
            aria-label={t('pages.index.exportEncrypted')}
            disabled={!exportPassword}
            onClick={exportEncrypted}
            icon={<DownloadOutlined aria-hidden />}
          />
        </div>
      </div>
    </Modal>
  );
}
