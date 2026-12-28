import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, Input, Modal, Spin, message } from 'antd';
import { CopyOutlined } from '@ant-design/icons';

import { fetchCustomerMessage } from '@/api/queries/useClientExtras';
import { copyText } from './clientDefaults';

// Ready-to-send customer text (item 18): sub link, quota/remaining and
// Jalali expiry, rendered by the backend; here it is shown and copied.
export default function CustomerMessageModal({
  open,
  email,
  onOpenChange,
}: {
  open: boolean;
  email: string;
  onOpenChange: (open: boolean) => void;
}) {
  const { t } = useTranslation();
  const [messageApi, messageContextHolder] = message.useMessage();
  const [loaded, setLoaded] = useState<{ email: string; text: string } | null>(null);
  const text = loaded?.email === email ? loaded.text : '';
  const loading = open && !!email && loaded?.email !== email;
  const setText = (next: string) => setLoaded({ email, text: next });

  useEffect(() => {
    if (!open || !email) return;
    let cancelled = false;
    fetchCustomerMessage(email).then((msg) => {
      if (cancelled) return;
      if (!msg?.success || !msg.obj) {
        messageApi.error(msg?.msg || t('somethingWentWrong'));
        setLoaded({ email, text: '' });
        return;
      }
      setLoaded({ email, text: msg.obj.text || '' });
    });
    return () => {
      cancelled = true;
    };
  }, [open, email, messageApi, t]);

  async function copy() {
    if (await copyText(text)) messageApi.success(t('copySuccess'));
  }

  return (
    <>
      {messageContextHolder}
      <Modal
        open={open}
        title={t('pages.clients.customerMessageTitle', { email })}
        destroyOnHidden
        onCancel={() => onOpenChange(false)}
        footer={[
          <Button key="close" onClick={() => onOpenChange(false)}>
            {t('cancel')}
          </Button>,
          <Button
            key="copy"
            type="primary"
            icon={<CopyOutlined aria-hidden />}
            disabled={!text}
            onClick={copy}
          >
            {t('copy')}
          </Button>,
        ]}
      >
        <Spin spinning={loading}>
          <Input.TextArea
            rows={12}
            aria-label={t('pages.clients.customerMessage')}
            value={text}
            onChange={(e) => setText(e.target.value)}
          />
        </Spin>
      </Modal>
    </>
  );
}
