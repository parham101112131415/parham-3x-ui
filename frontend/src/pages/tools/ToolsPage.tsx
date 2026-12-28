import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { ConfigProvider, Layout, Tabs, Typography } from 'antd';
import { DashboardOutlined, SafetyCertificateOutlined, ToolOutlined } from '@ant-design/icons';

import { useTheme } from '@/hooks/useTheme';
import AppSidebar from '@/layouts/AppSidebar';
import DiagnosticsTab from './DiagnosticsTab';
import SecurityTab from './SecurityTab';
import OpsTab from './OpsTab';

export default function ToolsPage() {
  const { t } = useTranslation();
  const { isDark, isUltra, antdThemeConfig } = useTheme();

  const pageClass = useMemo(() => {
    const classes = ['tools-page'];
    if (isDark) classes.push('is-dark');
    if (isUltra) classes.push('is-ultra');
    return classes.join(' ');
  }, [isDark, isUltra]);

  return (
    <ConfigProvider theme={antdThemeConfig}>
      <Layout className={pageClass}>
        <AppSidebar />
        <Layout className="content-shell">
          <Layout.Content className="content-area">
            <Typography.Title level={3}>
              <ToolOutlined aria-hidden /> {t('pages.tools.title')}
            </Typography.Title>
            <Tabs
              defaultActiveKey="diagnostics"
              items={[
                {
                  key: 'diagnostics',
                  label: (
                    <>
                      <DashboardOutlined aria-hidden /> {t('pages.tools.tabs.diagnostics')}
                    </>
                  ),
                  children: <DiagnosticsTab />,
                },
                {
                  key: 'security',
                  label: (
                    <>
                      <SafetyCertificateOutlined aria-hidden /> {t('pages.tools.tabs.security')}
                    </>
                  ),
                  children: <SecurityTab />,
                },
                {
                  key: 'ops',
                  label: (
                    <>
                      <ToolOutlined aria-hidden /> {t('pages.tools.tabs.ops')}
                    </>
                  ),
                  children: <OpsTab />,
                },
              ]}
            />
          </Layout.Content>
        </Layout>
      </Layout>
    </ConfigProvider>
  );
}
