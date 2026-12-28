import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { useNavigate } from 'react-router';
import { useTranslation } from 'react-i18next';
import { AutoComplete, Input, Spin } from 'antd';
import type { DefaultOptionType } from 'antd/es/select';
import { GlobalOutlined, ImportOutlined, SearchOutlined, TeamOutlined } from '@ant-design/icons';

import { HttpUtil } from '@/utils';
import './GlobalSearch.css';

// Sidebar quick search across clients, inbounds and hosts. Clients are
// searched server-side (paged endpoint); the small inbound/host lists are
// fetched once, lazily on the first query, and filtered locally.
const MIN_QUERY_LENGTH = 2;
const DEBOUNCE_MS = 250;
const MAX_PER_GROUP = 5;

interface ClientHit {
  email?: string;
  subId?: string;
}

interface InboundHit {
  id: number;
  remark?: string;
  tag?: string;
  protocol?: string;
  port?: number;
}

interface HostHit {
  groupId: string;
  remark?: string;
  hosts?: string[];
  isDisabled?: boolean;
}

interface SearchResults {
  query: string;
  clients: ClientHit[];
  inbounds: InboundHit[];
  hosts: HostHit[];
}

const EMPTY_RESULTS: SearchResults = { query: '', clients: [], inbounds: [], hosts: [] };

function includesQuery(query: string, ...fields: (string | number | undefined)[]): boolean {
  return fields.some((f) => f !== undefined && String(f).toLowerCase().includes(query));
}

export default function GlobalSearch({ onNavigate }: { onNavigate?: () => void }) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const [value, setValue] = useState('');
  const [results, setResults] = useState<SearchResults>(EMPTY_RESULTS);
  const [loading, setLoading] = useState(false);
  const [open, setOpen] = useState(false);
  // Inbound/host lists are near-static; cache them for this sidebar mount.
  const listsRef = useRef<{ inbounds: InboundHit[]; hosts: HostHit[] } | null>(null);

  const fetchLists = useCallback(async () => {
    if (listsRef.current) return listsRef.current;
    const [inboundMsg, hostMsg] = await Promise.all([
      HttpUtil.get<InboundHit[]>('/panel/api/inbounds/options', undefined, { silent: true }),
      HttpUtil.get<HostHit[]>('/panel/api/hosts/list', undefined, { silent: true }),
    ]);
    const lists = {
      inbounds: inboundMsg?.success && Array.isArray(inboundMsg.obj) ? inboundMsg.obj : [],
      hosts: hostMsg?.success && Array.isArray(hostMsg.obj) ? hostMsg.obj : [],
    };
    // Only cache a complete answer so a transient failure retries next query.
    if (inboundMsg?.success && hostMsg?.success) listsRef.current = lists;
    return lists;
  }, []);

  const onChange = useCallback((next: string) => {
    setValue(next);
    if (next.trim().length < MIN_QUERY_LENGTH) {
      setResults(EMPTY_RESULTS);
      setLoading(false);
      setOpen(false);
    }
  }, []);

  useEffect(() => {
    const query = value.trim().toLowerCase();
    if (query.length < MIN_QUERY_LENGTH) return;
    let current = true;
    const controller = new AbortController();
    const timer = window.setTimeout(() => {
      setLoading(true);
      setOpen(true);
      const clientsPromise = HttpUtil.get<{ items?: ClientHit[] }>(
        `/panel/api/clients/list/paged?search=${encodeURIComponent(query)}&pageSize=${MAX_PER_GROUP}`,
        undefined,
        { silent: true, signal: controller.signal },
      ).then((msg) =>
        msg?.success && Array.isArray(msg.obj?.items) ? (msg.obj.items as ClientHit[]) : [],
      );
      Promise.all([clientsPromise, fetchLists()])
        .then(([clients, lists]) => {
          if (!current) return;
          setResults({
            query,
            clients: clients.filter((c) => c.email).slice(0, MAX_PER_GROUP),
            inbounds: lists.inbounds
              .filter((ib) => includesQuery(query, ib.remark, ib.tag, ib.protocol, ib.port))
              .slice(0, MAX_PER_GROUP),
            hosts: lists.hosts
              .filter((h) => includesQuery(query, h.remark, ...(h.hosts ?? [])))
              .slice(0, MAX_PER_GROUP),
          });
        })
        .finally(() => {
          if (current) setLoading(false);
        });
    }, DEBOUNCE_MS);
    return () => {
      current = false;
      controller.abort();
      window.clearTimeout(timer);
    };
  }, [value, fetchLists]);

  const option = useCallback(
    (path: string, icon: ReactNode, main: string, sub?: string): DefaultOptionType => ({
      value: path,
      label: (
        <span className="global-search-hit">
          {icon}
          <span className="global-search-hit-main">{main}</span>
          {sub ? <span className="global-search-hit-sub">{sub}</span> : null}
        </span>
      ),
    }),
    [],
  );

  const options = useMemo<DefaultOptionType[]>(() => {
    if (!results.query) return [];
    const groups: DefaultOptionType[] = [];
    if (results.clients.length > 0) {
      groups.push({
        label: t('menu.clients'),
        options: results.clients.map((c) =>
          option(
            `/clients?search=${encodeURIComponent(c.email ?? '')}`,
            <TeamOutlined aria-hidden />,
            c.email ?? '',
          ),
        ),
      });
    }
    if (results.inbounds.length > 0) {
      groups.push({
        label: t('menu.inbounds'),
        options: results.inbounds.map((ib) =>
          option(
            `/inbounds?search=${encodeURIComponent(ib.remark || String(ib.port ?? ''))}`,
            <ImportOutlined aria-hidden />,
            ib.remark || ib.tag || `#${ib.id}`,
            [ib.protocol, ib.port].filter(Boolean).join(' · '),
          ),
        ),
      });
    }
    if (results.hosts.length > 0) {
      groups.push({
        label: t('menu.hosts'),
        options: results.hosts.map((h) =>
          option(
            `/hosts?search=${encodeURIComponent(h.remark || h.hosts?.find(Boolean) || '')}`,
            <GlobalOutlined aria-hidden />,
            h.remark || h.hosts?.find(Boolean) || h.groupId,
            h.hosts?.find(Boolean),
          ),
        ),
      });
    }
    if (groups.length === 0 && !loading) {
      groups.push({
        label: t('globalSearch.noResults'),
        options: [{ value: '', label: t('globalSearch.noResults'), disabled: true }],
      });
    }
    return groups;
  }, [results, loading, option, t]);

  const onSelect = useCallback(
    (path: string) => {
      if (!path) return;
      setValue('');
      setResults(EMPTY_RESULTS);
      setOpen(false);
      onNavigate?.();
      navigate(path);
    },
    [navigate, onNavigate],
  );

  return (
    <AutoComplete
      className="global-search"
      value={value}
      options={options}
      open={open && options.length > 0}
      filterOption={false}
      aria-label={t('globalSearch.placeholder')}
      onChange={onChange}
      onSelect={onSelect}
      onBlur={() => setOpen(false)}
      popupMatchSelectWidth={280}
    >
      <Input
        allowClear
        prefix={<SearchOutlined aria-hidden />}
        suffix={loading ? <Spin size="small" /> : null}
        placeholder={t('globalSearch.placeholder')}
        aria-label={t('globalSearch.placeholder')}
      />
    </AutoComplete>
  );
}
