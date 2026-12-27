import {
  Badge, Button, FilterBar, FilterField, Input, RowActions,
  Select, SelectContent, SelectItem, SelectTrigger, SelectValue,
} from '@modra/react';
import type { ColumnDef } from '@tanstack/react-table';
import { Trash2 } from '@/ui/icons';
import React, { useCallback, useMemo, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { requireInt64String } from '@/api/identifier';
import { websiteBatchDelete, websiteDelete, websiteSearch, type IWebsiteSearchRequest, type Website } from '@/api/website';
import { CertificateManagerDialog, type CertificateTargetHost } from '@/components/CertificateManagerDialog';
import { confirmDanger } from '@/ui/confirmAction';
import { notifySuccess } from '@/ui/notify';
import ServerDataTable from '@/ui/ServerDataTable';
import { WorkbenchPage } from '@/ui/workbench';
import { buildWebsiteSearchRequest, websiteBatchDeleteResultText, websiteListOperationPath } from './websiteListState';
import { websiteAnalyticsPath } from '@/utils/analyticsLinks';
import { useCapabilities } from '@/hooks/useCapabilities';

type CertificateFilter = 'all' | 'true' | 'false';
interface FilterValues { domain: string; upstream: string; hasCertificate: CertificateFilter }
const EMPTY_FILTERS: FilterValues = { domain: '', upstream: '', hasCertificate: 'all' };

const searchWebsites = (request: Record<string, unknown>) => websiteSearch(request as IWebsiteSearchRequest);
const getWebsiteRowId = (row: Website) => row.id;

const toSearchRequest = (values: FilterValues): IWebsiteSearchRequest => buildWebsiteSearchRequest({
  domain: values.domain,
  upstream: values.upstream,
  hasCertificate: values.hasCertificate === 'all' ? undefined : values.hasCertificate === 'true',
});

const websiteCertificateHosts = (record: Website): CertificateTargetHost[] => {
  const result: CertificateTargetHost[] = [];
  const bindings = [...(record.hostBindings ?? [])].sort((a, b) => (a.role === 'primary' ? -1 : b.role === 'primary' ? 1 : 0));
  for (const binding of bindings) {
    if (binding.hostname?.trim()) {
      result.push({
        hostname: binding.hostname,
        role: binding.role === 'primary' ? 'primary' : 'alias',
        autoRenew: binding.certificateMode === 'request',
      });
    }
  }
  if (record.defaultHost?.trim()) {
    result.push({ hostname: record.defaultHost, role: 'primary' });
  }
  for (const host of record.hosts ?? []) {
    if (host?.trim()) result.push({ hostname: host, role: 'alias' });
  }
  return result;
};

const List: React.FC = () => {
  const navigate = useNavigate();
  const { hasFeature } = useCapabilities();
  const analyticsEnabled = hasFeature('analytics');
  const [reloadKey, setReloadKey] = useState(0);
  const [draftFilters, setDraftFilters] = useState<FilterValues>(EMPTY_FILTERS);
  const [appliedFilters, setAppliedFilters] = useState<Record<string, unknown>>({});
  const [selectedRowKeys, setSelectedRowKeys] = useState<string[]>([]);
  const [certTarget, setCertTarget] = useState<{ title: string; hosts: CertificateTargetHost[] } | null>(null);
  const clearSelection = useCallback(() => setSelectedRowKeys([]), []);
  const reload = () => setReloadKey((value) => value + 1);
  const openCertManager = (record: Website) => {
    setCertTarget({
      title: `证书管理 · ${record.name}`,
      hosts: websiteCertificateHosts(record),
    });
  };

  const applyFilters = () => {
    setAppliedFilters({ ...toSearchRequest(draftFilters) });
    setSelectedRowKeys([]);
  };
  const resetFilters = () => {
    setDraftFilters(EMPTY_FILTERS);
    setAppliedFilters({});
    setSelectedRowKeys([]);
  };

  const deleteOne = (record: Website) => {
    const pkValue = requireInt64String(record.id, '网站 ID');
    confirmDanger({
      title: '确认删除此资源？',
      description: '删除后将无法恢复。',
      confirmText: '删除',
      onConfirm: async () => {
        await websiteDelete({ id: pkValue });
        notifySuccess('站点已删除');
        reload();
      },
    });
  };

  const deleteSelected = () => {
    const ids = selectedRowKeys;
    confirmDanger({
      title: `确认删除已选择的 ${ids.length} 个站点？`,
      description: '删除后将无法恢复。',
      confirmText: '批量删除',
      onConfirm: async () => {
        const response = await websiteBatchDelete({ ids });
        notifySuccess(websiteBatchDeleteResultText(response.data));
        setSelectedRowKeys([]);
        reload();
      },
    });
  };

  const columns = useMemo<ColumnDef<Website, unknown>[]>(() => [
    {
      id: 'name',
      header: '站点名称',
      size: 260,
      cell: ({ row }) => {
        const siteId = requireInt64String(row.original.id, '网站 ID');
        const target = analyticsEnabled ? websiteAnalyticsPath(siteId) : websiteListOperationPath('edit', siteId);
        return <Button variant="link" className="h-auto p-0" onClick={() => navigate(target)}>{row.original.name}</Button>;
      },
    },
    {
      id: 'primaryHost',
      header: '主站 Host',
      size: 260,
      cell: ({ row }) => {
        const primaries = (row.original.hostBindings ?? []).filter((host) => host.role === 'primary').map((host) => host.hostname).filter(Boolean);
        if (primaries.length === 0) return row.original.defaultHost ?? '未配置';
        const text = primaries.length > 2 ? `${primaries.slice(0, 2).join('、')} 等 ${primaries.length} 个` : primaries.join('、');
        return <span className="block max-w-[320px] truncate" title={primaries.join(', ')}>{text}</span>;
      },
    },
    {
      id: 'aliasHosts',
      header: '别名域名',
      size: 200,
      cell: ({ row }) => {
        const aliases = (row.original.hostBindings ?? []).filter((host) => host.role === 'alias').map((host) => host.hostname);
        if (aliases.length === 0) return <span className="text-muted-foreground">-</span>;
        const text = aliases.length > 2 ? `${aliases.slice(0, 2).join('、')} 等 ${aliases.length} 个` : aliases.join('、');
        return <span className="block max-w-[320px] truncate" title={aliases.join(', ')}>{text}</span>;
      },
    },
    {
      id: 'defaultDestination',
      header: '默认上游',
      size: 280,
      cell: ({ row }) => {
        const upstream = row.original.defaultDestination;
        return upstream ? <span className="block max-w-[320px] truncate" title={upstream}>{upstream}</span> : <span className="text-muted-foreground">-</span>;
      },
    },
    { id: 'proxyRules', header: '转发规则', size: 72, cell: ({ row }) => `${row.original.proxyRules?.length ?? 0} 条` },
    {
      id: 'hasCertificate',
      header: '证书',
      size: 76,
      cell: ({ row }) => (
        <button
          type="button"
          className="cursor-pointer rounded focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          aria-label={`管理 ${row.original.name} 的证书（${row.original.hasCertificate ? '有效' : '无'}）`}
          title="点击管理证书"
          onClick={() => openCertManager(row.original)}
        >
          {row.original.hasCertificate ? <Badge variant="success">已配置</Badge> : <Badge variant="secondary">无</Badge>}
        </button>
      ),
    },
    {
      id: 'ipAccessMode',
      header: 'IP 访问',
      size: 80,
      cell: ({ row }) => ({ disabled: '不限制', blacklist: '黑名单', whitelist: '白名单' } as const)[row.original.ipAccessMode ?? 'disabled'],
    },
    {
      id: 'isMaintenanceMode',
      header: '访问状态',
      size: 84,
      cell: ({ row }) => row.original.isMaintenanceMode ? <Badge variant="warning">维护中</Badge> : <Badge variant="success">正常</Badge>,
    },
    {
      id: 'actions',
      header: '操作',
      size: 185,
      cell: ({ row }) => {
        const record = row.original;
        const go = (operation: 'analytics' | 'edit' | 'childRules') => () => navigate(websiteListOperationPath(operation, requireInt64String(record.id, '网站 ID')));
        return (
          <RowActions
            moreLabel={`更多操作：${record.name}`}
            primary={[
              { key: 'cert', label: '证书', onSelect: () => openCertManager(record) },
              ...(analyticsEnabled ? [{ key: 'analytics', label: '查看分析', onSelect: go('analytics') }] : []),
              { key: 'edit', label: '配置', onSelect: go('edit') },
            ]}
            more={[
              { key: 'childRules', label: '查看规则', onSelect: go('childRules') },
              { key: 'delete', label: '删除', destructive: true, onSelect: () => deleteOne(record) },
            ]}
          />
        );
      },
    },
    // 行内操作只依赖稳定的 navigate / setState，随能力开关变化重建列定义
    // eslint-disable-next-line react-hooks/exhaustive-deps
  ], [analyticsEnabled]);

  return (
    <WorkbenchPage
      eyebrow="CONFIGURATION / WEBSITES"
      title="网站"
      description="管理站点入口、默认上游和 TLS 覆盖范围。"
    >
      <div className="flex flex-col gap-4">
        <FilterBar
          columns={4}
          onApply={applyFilters}
          onReset={resetFilters}
          actions={<div className="ml-auto flex items-center gap-2">
            <Button type="button" variant="outline" onClick={reload}>刷新</Button>
            <Button type="button" onClick={() => navigate('../create')}>创建站点</Button>
          </div>}
        >
          <FilterField label="域名" htmlFor="website-filter-domain">
            <Input id="website-filter-domain" placeholder="默认或附加域名" value={draftFilters.domain} onChange={(event) => setDraftFilters((current) => ({ ...current, domain: event.target.value }))} />
          </FilterField>
          <FilterField label="上游地址" htmlFor="website-filter-upstream">
            <Input id="website-filter-upstream" placeholder="默认上游地址" value={draftFilters.upstream} onChange={(event) => setDraftFilters((current) => ({ ...current, upstream: event.target.value }))} />
          </FilterField>
          <FilterField label="证书" htmlFor="website-filter-certificate">
            <Select value={draftFilters.hasCertificate} onValueChange={(value) => setDraftFilters((current) => ({ ...current, hasCertificate: value as CertificateFilter }))}>
              <SelectTrigger id="website-filter-certificate"><SelectValue placeholder="全部" /></SelectTrigger>
              <SelectContent>
                <SelectItem value="all">全部</SelectItem>
                <SelectItem value="true">有证书</SelectItem>
                <SelectItem value="false">无证书</SelectItem>
              </SelectContent>
            </Select>
          </FilterField>
        </FilterBar>
        <ServerDataTable<Website>
          columns={columns}
          searchAction={searchWebsites}
          getRowId={getWebsiteRowId}
          filter={appliedFilters}
          reloadKey={reloadKey}
          selectedRowKeys={selectedRowKeys}
          onSelectedRowKeysChange={setSelectedRowKeys}
          onPageDataChange={clearSelection}
          fillHeight="viewport"
          fillHeightOffset={12}
          pinFirstColumn={{ maxWidth: 280 }}
          bulkActions={{
            selectionLabel: (count) => `已选择 ${count} 个站点`,
            actions: [{ key: 'delete', label: '批量删除', icon: <Trash2 className="size-4" aria-hidden="true" />, destructive: true, onSelect: deleteSelected }],
          }}
        />
      </div>
      <CertificateManagerDialog
        open={Boolean(certTarget)}
        onOpenChange={(open) => { if (!open) setCertTarget(null); }}
        title={certTarget?.title}
        hosts={certTarget?.hosts ?? []}
        onChanged={reload}
      />
    </WorkbenchPage>
  );
};
export default List;
