import {
  Alert, AlertDescription, AlertTitle, Badge, Button, DataTable, Descriptions, Form, FormControl, FormDescription, FormField,
  FormItem, FormLabel, FormMessage, Input, InputNumber, Select, SelectClearButton, SelectContent, SelectItem, SelectTrigger,
  SelectValue, Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle, Switch, Tabs, TabsContent, TabsList, TabsTrigger,
  Textarea, Tooltip, TooltipContent, TooltipTrigger, confirm,
} from '@modra/react';
import type { ColumnDef } from '@tanstack/react-table';
import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useForm, useWatch } from 'react-hook-form';
import type { Control } from 'react-hook-form';
import { Link } from 'react-router-dom';
import { useCapabilities } from '@/hooks/useCapabilities';
import {
  getRuntimeSetting,
  getRuntimeSettingStatus,
  getRuntimeAccessContext,
  getSmtpSetting,
  patchRuntimeSetting,
  restartRuntimeNodes,
  saveSmtpSetting,
  testSendSmtpSetting,
  type SmtpSettings,
  type RuntimeSetting,
  type RuntimeSettingSpec,
  type RuntimeAccessContext,
} from '@/api/systemSetting';
import {
  disableGatewayNode,
  deleteGatewayNode,
  reloadGatewayNode,
  restartGatewayNode,
  searchGatewayNodes,
  type GatewayNode,
} from '@/api/gatewayNode';
import { confirmDanger } from '@/ui/confirmAction';
import { notifyError, notifySuccess } from '@/ui/notify';
import { DataToolbar, SectionCard, WorkbenchPage, useUrlTab } from '@/ui/workbench';

const clone = <T,>(value: T): T => JSON.parse(JSON.stringify(value)) as T;

const getByPath = (obj: Record<string, any> | undefined, path: string[]): any => {
  let cur: any = obj;
  for (const part of path) {
    if (cur == null || typeof cur !== 'object') return undefined;
    cur = cur[part];
  }
  return cur;
};

const equalJSON = (a: unknown, b: unknown): boolean => JSON.stringify(a ?? null) === JSON.stringify(b ?? null);

const statusVariant: Record<GatewayNode['status'], 'success' | 'warning' | 'destructive'> = {
  active: 'success',
  draining: 'warning',
  disabled: 'destructive',
};

const DEFAULT_CIDRS = ['127.0.0.1/32', '10.0.0.0/8', '172.16.0.0/12', '192.168.0.0/16', '100.64.0.0/10', '::1/128', 'fc00::/7'];

const CLOUDFLARE_CIDRS = [
  '173.245.48.0/20',
  '103.21.244.0/22',
  '103.22.200.0/22',
  '103.31.4.0/22',
  '141.101.64.0/18',
  '108.162.192.0/18',
  '190.93.240.0/20',
  '188.114.96.0/20',
  '197.234.240.0/22',
  '198.41.128.0/17',
  '162.158.0.0/15',
  '104.16.0.0/13',
  '104.24.0.0/14',
  '172.64.0.0/13',
  '131.0.72.0/22',
  '2400:cb00::/32',
  '2606:4700::/32',
  '2803:f800::/32',
  '2405:b500::/32',
  '2405:8100::/32',
  '2a06:98c0::/29',
  '2c0f:f248::/32',
];

const validIPv4 = (address: string): boolean => {
  const octets = address.split('.');
  return octets.length === 4 && octets.every(item => /^\d+$/.test(item) && Number(item) <= 255);
};

const validIPv6 = (address: string): boolean => {
  if (!address.includes(':') || !/^[0-9a-fA-F:.]+$/.test(address)) return false;
  const doubleColonParts = address.split('::');
  if (doubleColonParts.length > 2) return false;
  const parseGroups = (part: string, allowEmbeddedIPv4: boolean): number | null => {
    if (!part) return 0;
    const segments = part.split(':');
    let count = 0;
    for (let i = 0; i < segments.length; i++) {
      const seg = segments[i];
      if (!seg) return null;
      if (seg.includes('.')) {
        if (!allowEmbeddedIPv4 || i !== segments.length - 1 || !validIPv4(seg)) return null;
        count += 2;
      } else if (/^[0-9a-fA-F]{1,4}$/.test(seg)) {
        count += 1;
      } else {
        return null;
      }
    }
    return count;
  };
  if (doubleColonParts.length === 1) {
    return parseGroups(doubleColonParts[0], true) === 8;
  }
  const left = parseGroups(doubleColonParts[0], false);
  const right = parseGroups(doubleColonParts[1], true);
  return left !== null && right !== null && left + right < 8;
};

const validCIDR = (value: string): boolean => {
  const [address, prefix, extra] = value.trim().split('/');
  if (!address || !prefix || extra !== undefined || !/^\d+$/.test(prefix)) return false;
  const bits = Number(prefix);
  if (validIPv4(address)) return bits <= 32;
  return validIPv6(address) && bits <= 128;
};

type FormValues = Record<string, any>;
type Ctl = Control<FormValues>;

interface BaseFieldProps {
  control: Ctl;
  name: string;
  label: string;
  labelExtra?: React.ReactNode;
  className?: string;
  extra?: React.ReactNode;
}

const FieldHeader: React.FC<{ label: string; extra?: React.ReactNode }> = ({ label, extra }) => (
  <div className="flex items-center justify-between gap-2">
    <FormLabel>{label}</FormLabel>
    {extra}
  </div>
);

const TextField: React.FC<BaseFieldProps & { placeholder?: string; type?: string; rules?: Record<string, any> }> = ({ control, name, label, labelExtra, className, extra, placeholder, type, rules }) => (
  <FormField
    control={control}
    name={name}
    rules={rules}
    render={({ field }) => (
      <FormItem className={className}>
        <FieldHeader label={label} extra={labelExtra} />
        <FormControl><Input {...field} value={field.value ?? ''} type={type} placeholder={placeholder} /></FormControl>
        {extra ? <FormDescription>{extra}</FormDescription> : null}
        <FormMessage />
      </FormItem>
    )}
  />
);

const NumberField: React.FC<BaseFieldProps & { min?: number; max?: number }> = ({ control, name, label, labelExtra, className, min, max }) => (
  <FormField
    control={control}
    name={name}
    render={({ field }) => (
      <FormItem className={className}>
        <FieldHeader label={label} extra={labelExtra} />
        <FormControl><InputNumber value={field.value ?? null} onValueChange={field.onChange} min={min} max={max} /></FormControl>
        <FormMessage />
      </FormItem>
    )}
  />
);

const SwitchField: React.FC<BaseFieldProps> = ({ control, name, label, labelExtra, className }) => (
  <FormField
    control={control}
    name={name}
    render={({ field }) => (
      <FormItem className={className}>
        <FieldHeader label={label} extra={labelExtra} />
        <FormControl><Switch checked={Boolean(field.value)} onCheckedChange={field.onChange} /></FormControl>
      </FormItem>
    )}
  />
);

const SelectField: React.FC<BaseFieldProps & { options: Array<{ value: string; label: string }> }> = ({ control, name, label, labelExtra, className, options }) => (
  <FormField
    control={control}
    name={name}
    render={({ field }) => (
      <FormItem className={className}>
        <FieldHeader label={label} extra={labelExtra} />
        <Select value={field.value ?? undefined} onValueChange={field.onChange}>
          <FormControl>
            <SelectTrigger><SelectValue /></SelectTrigger>
          </FormControl>
          <SelectContent>
            {options.map(option => <SelectItem key={option.value} value={option.value}>{option.label}</SelectItem>)}
          </SelectContent>
        </Select>
        <FormMessage />
      </FormItem>
    )}
  />
);

/** 表单值是 string[]，界面上按“每行一个”编辑。 */
const CidrField: React.FC<BaseFieldProps & { rows: number; below?: React.ReactNode }> = ({ control, name, label, labelExtra, className, rows, below }) => (
  <FormField
    control={control}
    name={name}
    render={({ field }) => (
      <FormItem className={className}>
        <FieldHeader label={label} extra={labelExtra} />
        <FormControl>
          <Textarea
            rows={rows}
            value={Array.isArray(field.value) ? field.value.join('\n') : ''}
            onChange={event => field.onChange(event.target.value.split(/\r?\n/))}
          />
        </FormControl>
        {below}
      </FormItem>
    )}
  />
);

const GRID = 'grid grid-cols-1 gap-4 md:grid-cols-3';

const RUNTIME_GROUP_KEYS = ['proxy', 'collection', 'acme', 'logging', 'network', 'advanced'];

type EditableGroup = 'proxy' | 'collection' | 'acme' | 'logging' | 'network';

const ACME_PROD_DIRECTORY = 'https://acme-v02.api.letsencrypt.org/directory';
const ACME_STAGING_DIRECTORY = 'https://acme-staging-v02.api.letsencrypt.org/directory';

const isPlaceholderAcmeEmail = (email?: string | null): boolean => {
  const trimmed = String(email ?? '').trim().toLowerCase();
  if (!trimmed || !trimmed.includes('@')) return true;
  const domain = trimmed.split('@')[1] ?? '';
  return !domain || domain === 'example.com' || domain === 'example.org' || domain === 'example.net' || domain.endsWith('.example');
};

const CLUSTER_NODE_CONFIG_EXAMPLE = `{
  "configVersion": 1,
  "database": {
    "dsn": "postgres://yaginx:<PASSWORD>@<PG_HOST>:5432/yaginx?sslmode=require"
  },
  "ports": {
    "bindAddress": "0.0.0.0",
    "http": 80,
    "https": 443,
    "proxyHttp": 9080,
    "proxyHttps": 9443,
    "management": 9090
  }
}`;

const formatUnixTime = (seconds?: number | null): string => (seconds ? new Date(seconds * 1000).toLocaleString() : '—');

const GROUP_FIELD_MAPPINGS: Record<Exclude<EditableGroup, 'network'>, Array<{ key: string; path: string[] }>> = {
  proxy: [
    { key: 'runtime.proxy.activity_timeout', path: ['proxy', 'activityTimeout'] },
    { key: 'runtime.proxy.response_header_timeout', path: ['proxy', 'responseHeaderTimeout'] },
    { key: 'runtime.proxy.max_concurrent_requests', path: ['proxy', 'maxConcurrentRequests'] },
    { key: 'runtime.proxy.max_request_header_bytes', path: ['proxy', 'maxRequestHeaderBytes'] },
    { key: 'runtime.proxy.max_request_body_bytes', path: ['proxy', 'maxRequestBodyBytes'] },
    { key: 'runtime.proxy.max_idle_connections_per_host', path: ['proxy', 'maxIdleConnectionsPerHost'] },
  ],
  collection: [
    { key: 'runtime.traffic_aggregation.enabled', path: ['trafficAggregation', 'enabled'] },
    { key: 'runtime.traffic_aggregation.record_unknown_hosts', path: ['trafficAggregation', 'recordUnknownHosts'] },
    { key: 'runtime.traffic_aggregation.flush_interval', path: ['trafficAggregation', 'flushInterval'] },
    { key: 'runtime.traffic_aggregation.retention_days', path: ['trafficAggregation', 'retentionDays'] },
    { key: 'runtime.request_history.enabled', path: ['requestHistory', 'enabled'] },
    { key: 'runtime.request_history.record_mode', path: ['requestHistory', 'recordMode'] },
    { key: 'runtime.request_history.retention_hours', path: ['requestHistory', 'retentionHours'] },
  ],
  acme: [
    { key: 'runtime.acme.email', path: ['acme', 'email'] },
    { key: 'runtime.acme.directory_url', path: ['acme', 'directoryURL'] },
    { key: 'runtime.acme.key_value_endpoint_url', path: ['acme', 'keyValueEndpointURL'] },
    { key: 'runtime.acme.renew_before', path: ['acme', 'renewBefore'] },
  ],
  logging: [
    { key: 'runtime.observability.log_level', path: ['observability', 'logLevel'] },
    { key: 'runtime.observability.log_format', path: ['observability', 'logFormat'] },
  ],
};

const formatSpecValue = (value: unknown): string => {
  if (value === undefined || value === null) return '';
  if (typeof value === 'string') return value;
  return JSON.stringify(value);
};

const parseSpecInput = (raw: string, valueType: string): any => {
  const trimmed = raw.trim();
  if (valueType === 'string' || valueType === 'duration') return trimmed;
  if (valueType === 'boolean') {
    if (trimmed === 'true') return true;
    if (trimmed === 'false') return false;
    throw new Error('请输入 true 或 false');
  }
  if (valueType === 'integer') {
    if (!trimmed) throw new Error('请输入有效整数');
    const parsed = Number(trimmed);
    if (!Number.isInteger(parsed)) throw new Error('请输入有效整数');
    return parsed;
  }
  if (valueType === 'number') {
    if (!trimmed) throw new Error('请输入有效数字');
    const parsed = Number(trimmed);
    if (Number.isNaN(parsed)) throw new Error('请输入有效数字');
    return parsed;
  }
  return JSON.parse(trimmed);
};

const RuntimeSettings: React.FC = () => {
  const [runtimeGroup, setRuntimeGroup] = useUrlTab(RUNTIME_GROUP_KEYS, 'group');
  const form = useForm<FormValues>({ defaultValues: {} });
  const [runtime, setRuntime] = useState<RuntimeSetting | null>(null);
  const [loading, setLoading] = useState(false);
  const [restarting, setRestarting] = useState(false);
  const [status, setStatus] = useState<any>(null);
  const [accessContext, setAccessContext] = useState<RuntimeAccessContext | null>(null);
  const [advancedFilter, setAdvancedFilter] = useState('');
  const [editingKey, setEditingKey] = useState<string | null>(null);
  const [editingRaw, setEditingRaw] = useState('');

  const load = async (scope: 'all' | 'none' | EditableGroup | { keyPath: string[] } = 'all') => {
    const [setting, currentStatus, access] = await Promise.all([getRuntimeSetting(), getRuntimeSettingStatus(), getRuntimeAccessContext()]);
    const nextConfig = setting.code === 200 ? setting.data?.config : undefined;
    if (setting.code === 200) {
      setRuntime(setting.data);
    }
    if (currentStatus.code === 200) setStatus(currentStatus.data);
    if (access.code === 200) setAccessContext(access.data);

    if (nextConfig) {
      if (scope === 'all') {
        form.reset(clone(nextConfig));
      } else if (typeof scope === 'object' && 'keyPath' in scope) {
        const fieldName = scope.keyPath.join('.');
        form.setValue(fieldName, clone(getByPath(nextConfig, scope.keyPath)));
      } else if (scope === 'network') {
        const networkPaths: string[][] = [
          ['management', 'allowedCIDRs'],
          ['listeners', 'proxyProtocol', 'trustedCIDRs'],
          ['listeners', 'proxyProtocol', 'headerTimeout'],
          ['proxy', 'realIP', 'header'],
          ['proxy', 'realIP', 'recursive'],
          ['proxy', 'realIP', 'trustedCIDRs'],
        ];
        for (const path of networkPaths) {
          form.setValue(path.join('.'), clone(getByPath(nextConfig, path)));
        }
      } else if (scope !== 'none') {
        for (const item of GROUP_FIELD_MAPPINGS[scope]) {
          form.setValue(item.path.join('.'), clone(getByPath(nextConfig, item.path)));
        }
      }
    }

    if (scope === 'all' || scope === 'network') {
      const effective = access.code === 200 && access.data?.allowedCIDRs?.length ? access.data.allowedCIDRs : DEFAULT_CIDRS;
      const emptyList = (path: string) => !(form.getValues(path) ?? []).length;
      if (emptyList('management.allowedCIDRs')) form.setValue('management.allowedCIDRs', effective);
      if (emptyList('listeners.proxyProtocol.trustedCIDRs')) form.setValue('listeners.proxyProtocol.trustedCIDRs', DEFAULT_CIDRS);
      if (!form.getValues('listeners.proxyProtocol.headerTimeout')) form.setValue('listeners.proxyProtocol.headerTimeout', '30s');
      if (!form.getValues('proxy.realIP.header')) form.setValue('proxy.realIP.header', 'CF-Connecting-IP');
      if (form.getValues('proxy.realIP.recursive') === undefined) form.setValue('proxy.realIP.recursive', true);
      if (!Array.isArray(form.getValues('proxy.realIP.trustedCIDRs'))) form.setValue('proxy.realIP.trustedCIDRs', []);
    }
  };

  useEffect(() => { void load('all'); }, []);

  const overrides = runtime?.overrides ?? {};

  const resetSingleKey = async (settingKey: string) => {
    setLoading(true);
    try {
      const response = await patchRuntimeSetting({
        resetKeys: [settingKey],
        expectedRevision: runtime?.revision ?? null,
        restart: false,
      });
      if (response.code === 200) {
        notifySuccess(`已恢复默认：${settingKey}`);
        const spec = (runtime?.specs ?? []).find(item => item.key === settingKey);
        await load(spec ? { keyPath: spec.path } : 'all');
      } else if (response.msg) notifyError(response.msg);
    } finally {
      setLoading(false);
    }
  };

  const renderOverrideBadge = (settingKey: string) => {
    if (!overrides[settingKey]) return null;
    return (
      <span className="inline-flex items-center gap-1.5">
        <Badge variant="secondary">已自定义</Badge>
        <button
          type="button"
          className="text-xs text-muted-foreground underline hover:text-foreground"
          disabled={loading}
          onClick={() => void resetSingleKey(settingKey)}
        >
          恢复默认
        </button>
      </span>
    );
  };

  const saveGroup = async (group: EditableGroup) => {
    const formValues = clone(form.getValues());
    const currentConfig = runtime?.config ?? {};
    const patchValues: Record<string, any> = {};

    if (group === 'network') {
      const cidrs = Array.from(new Set((formValues.management?.allowedCIDRs ?? []).map((cidr: string) => cidr.trim()).filter(Boolean))) as string[];
      const trusted = Array.from(new Set((formValues.listeners?.proxyProtocol?.trustedCIDRs ?? []).map((cidr: string) => cidr.trim()).filter(Boolean))) as string[];
      const headerTimeout = String(formValues.listeners?.proxyProtocol?.headerTimeout ?? '').trim() || '30s';
      const realIPTrusted = Array.from(new Set((formValues.proxy?.realIP?.trustedCIDRs ?? []).map((cidr: string) => cidr.trim()).filter(Boolean))) as string[];
      const realIPHeader = String(formValues.proxy?.realIP?.header ?? '').trim() || 'CF-Connecting-IP';
      const realIPRecursive = Boolean(formValues.proxy?.realIP?.recursive ?? true);

      if (cidrs.length === 0 || cidrs.some((cidr: string) => !validCIDR(cidr))) {
        notifyError('请输入至少一个有效的管理 CIDR（每行一个）');
        return;
      }
      if (trusted.length === 0 || trusted.some((cidr: string) => !validCIDR(cidr))) {
        notifyError('请输入至少一个有效的 PROXY 信任网段 CIDR（每行一个）');
        return;
      }
      if (/[\s:]/.test(realIPHeader)) {
        notifyError('请输入有效的真实 IP 请求头名称（如 CF-Connecting-IP）');
        return;
      }
      if (realIPTrusted.some((cidr: string) => !validCIDR(cidr))) {
        notifyError('七层真实 IP 信任网段包含无效 CIDR（每行一个）');
        return;
      }

      const candidates: Array<[string, any, any]> = [
        ['runtime.management.allowed_cidrs', cidrs, getByPath(currentConfig, ['management', 'allowedCIDRs'])],
        ['runtime.listeners.proxy_protocol.trusted_cidrs', trusted, getByPath(currentConfig, ['listeners', 'proxyProtocol', 'trustedCIDRs'])],
        ['runtime.listeners.proxy_protocol.header_timeout', headerTimeout, getByPath(currentConfig, ['listeners', 'proxyProtocol', 'headerTimeout'])],
        ['runtime.proxy.real_ip', { header: realIPHeader, trustedCIDRs: realIPTrusted, recursive: realIPRecursive }, getByPath(currentConfig, ['proxy', 'realIP'])],
      ];
      for (const [key, nextVal, prevVal] of candidates) {
        if (!equalJSON(nextVal, prevVal)) {
          patchValues[key] = nextVal;
        }
      }
    } else {
      const mapping = GROUP_FIELD_MAPPINGS[group];
      const fieldNames = mapping.map(item => item.path.join('.'));
      if (!(await form.trigger(fieldNames))) return;
      for (const item of mapping) {
        const nextVal = getByPath(formValues, item.path);
        const prevVal = getByPath(currentConfig, item.path);
        if (!equalJSON(nextVal, prevVal)) {
          patchValues[item.key] = nextVal;
        }
      }
    }

    if (Object.keys(patchValues).length === 0) {
      notifySuccess('当前分组没有需要保存的变更');
      return;
    }

    setLoading(true);
    try {
      const response = await patchRuntimeSetting({
        values: patchValues,
        expectedRevision: runtime?.revision ?? null,
        restart: false,
      });
      if (response.code === 200) {
        notifySuccess('本组配置已保存，点击「滚动重启节点」即可生效');
        await load(group);
      } else if (response.msg) notifyError(response.msg);
    } finally {
      setLoading(false);
    }
  };

  const triggerRestart = async () => {
    await confirm({
      title: '滚动重启节点',
      description: '运行参数需要重启才能生效，确认后会按节点逐个 drain、重启并等待 ready。节点启动失败时会暂停后续节点。',
      confirmText: '立即滚动重启',
      onConfirm: async () => {
        setRestarting(true);
        try {
          const response = await restartRuntimeNodes();
          if (response.code === 200) {
            notifySuccess('滚动重启已排队');
            await load('none');
          } else if (response.msg) notifyError(response.msg);
        } finally {
          setRestarting(false);
        }
      },
    });
  };

  const saveAdvancedKey = async (spec: RuntimeSettingSpec) => {
    let parsed: any;
    try {
      parsed = parseSpecInput(editingRaw, spec.valueType);
    } catch (err) {
      notifyError(err instanceof Error ? err.message : '参数格式无效');
      return;
    }
    setLoading(true);
    try {
      const response = await patchRuntimeSetting({
        values: { [spec.key]: parsed },
        expectedRevision: runtime?.revision ?? null,
        restart: false,
      });
      if (response.code === 200) {
        notifySuccess(`已保存 ${spec.key}`);
        setEditingKey(null);
        await load({ keyPath: spec.path });
      } else if (response.msg) notifyError(response.msg);
    } finally {
      setLoading(false);
    }
  };

  const { isLiteMode } = useCapabilities();
  const advancedSpecs = useMemo(() => {
    const liteHiddenPrefixes = ['configSync', 'resourceReports', 'trafficAggregation', 'requestHistory'];
    const specs = (runtime?.specs ?? []).filter((spec) => {
      if (spec.group !== 'advanced') return false;
      if (isLiteMode && spec.path.length > 0 && liteHiddenPrefixes.includes(spec.path[0])) return false;
      return true;
    });
    const keyword = advancedFilter.trim().toLowerCase();
    if (!keyword) return specs;
    return specs.filter(spec => spec.key.toLowerCase().includes(keyword) || spec.path.join('.').toLowerCase().includes(keyword));
  }, [runtime?.specs, advancedFilter, isLiteMode]);

  const addCurrentIP = () => {
    if (!accessContext?.clientIP) return;
    const suffix = accessContext.clientIP.includes(':') ? '/128' : '/32';
    const current: string[] = form.getValues('management.allowedCIDRs') ?? [];
    if (!current.includes(accessContext.clientIP + suffix)) {
      form.setValue('management.allowedCIDRs', [...current, accessContext.clientIP + suffix], { shouldDirty: true });
    }
  };

  const fillCloudflareCIDRs = () => {
    const current: string[] = (form.getValues('proxy.realIP.trustedCIDRs') ?? []).map((item: string) => item.trim()).filter(Boolean);
    const merged = Array.from(new Set([...current, ...CLOUDFLARE_CIDRS]));
    form.setValue('proxy.realIP.trustedCIDRs', merged, { shouldDirty: true });
    if (!String(form.getValues('proxy.realIP.header') ?? '').trim()) {
      form.setValue('proxy.realIP.header', 'CF-Connecting-IP', { shouldDirty: true });
    }
  };

  const { control } = form;
  const watchedAcmeEmail = useWatch({ control, name: 'acme.email' }) as string | undefined;
  const watchedAcmeDir = useWatch({ control, name: 'acme.directoryURL' }) as string | undefined;
  const acmeDirPreset = watchedAcmeDir === ACME_STAGING_DIRECTORY
    ? 'staging'
    : (!watchedAcmeDir || watchedAcmeDir === ACME_PROD_DIRECTORY)
      ? 'production'
      : 'custom';
  const overrideCount = Object.keys(overrides).length;

  return (
    <SectionCard title="运行参数" description="每个参数以独立 Key-Value 仅存覆盖项，未覆盖项自动沿用代码默认值。可先分 Tab 保存，再统一滚动重启。">
      {status?.pendingRestart ? (
        <Alert variant="warning" className="mb-4">
          <AlertTitle>存在待重启生效的运行配置变更</AlertTitle>
          <AlertDescription className="mt-1 flex flex-wrap items-center gap-3">
            <span>已保存的参数（含 ACME 邮箱、CA 目录等）在滚动重启节点前不会生效。</span>
            <Button type="button" size="sm" loading={restarting} onClick={() => void triggerRestart()}>立即滚动重启</Button>
            {!isLiteMode ? <Link className="text-sm font-medium text-primary hover:underline" to="/systems/nodes">查看节点状态 →</Link> : null}
          </AlertDescription>
        </Alert>
      ) : null}
      <Form {...form} layout="vertical">
        <form onSubmit={(event) => { event.preventDefault(); if (runtimeGroup !== 'advanced') void saveGroup(runtimeGroup as EditableGroup); }} noValidate>
          <Tabs value={runtimeGroup} onValueChange={setRuntimeGroup}>
            <div className="mb-4 flex flex-wrap items-center justify-between gap-3">
              <TabsList>
                <TabsTrigger value="proxy">代理连接</TabsTrigger>
                {!isLiteMode ? <TabsTrigger value="collection">数据采集</TabsTrigger> : null}
                <TabsTrigger value="acme">证书</TabsTrigger>
                <TabsTrigger value="logging">日志</TabsTrigger>
                <TabsTrigger value="network">访问网段</TabsTrigger>
                <TabsTrigger value="advanced">高级参数</TabsTrigger>
              </TabsList>
              <div className="flex flex-wrap items-center gap-2">
                {runtimeGroup !== 'advanced' ? (
                  <Button type="submit" loading={loading}>保存本组配置</Button>
                ) : null}
                <Button
                  type="button"
                  variant={status?.pendingRestart ? 'default' : 'outline'}
                  loading={restarting}
                  onClick={() => void triggerRestart()}
                >
                  滚动重启节点
                </Button>
                <Badge variant={status?.pendingRestart ? 'warning' : 'success'}>{status?.pendingRestart ? '存在待应用节点' : '节点配置已同步'}</Badge>
                {runtime ? <Badge variant="secondary">Revision {runtime.revision}</Badge> : null}
                {overrideCount > 0 ? <Badge variant="secondary">已自定义 {overrideCount} 项</Badge> : null}
              </div>
            </div>
            <TabsContent value="proxy">
              <div className={GRID}>
                <TextField control={control} name="proxy.activityTimeout" label="活动超时" labelExtra={renderOverrideBadge('runtime.proxy.activity_timeout')} placeholder="5m" />
                <TextField control={control} name="proxy.responseHeaderTimeout" label="响应头超时" labelExtra={renderOverrideBadge('runtime.proxy.response_header_timeout')} placeholder="30s" />
                <NumberField control={control} name="proxy.maxConcurrentRequests" label="最大并发请求" labelExtra={renderOverrideBadge('runtime.proxy.max_concurrent_requests')} min={1} max={65536} />
                <NumberField control={control} name="proxy.maxRequestHeaderBytes" label="最大请求头字节数" labelExtra={renderOverrideBadge('runtime.proxy.max_request_header_bytes')} min={8192} max={1048576} />
                <NumberField control={control} name="proxy.maxRequestBodyBytes" label="最大请求体字节数" labelExtra={renderOverrideBadge('runtime.proxy.max_request_body_bytes')} min={0} />
                <NumberField control={control} name="proxy.maxIdleConnectionsPerHost" label="每主机最大空闲连接" labelExtra={renderOverrideBadge('runtime.proxy.max_idle_connections_per_host')} min={1} max={4096} />
              </div>
            </TabsContent>
            <TabsContent value="collection">
              <div className={GRID}>
                <SwitchField control={control} name="trafficAggregation.enabled" label="启用流量聚合" labelExtra={renderOverrideBadge('runtime.traffic_aggregation.enabled')} />
                <SwitchField control={control} name="trafficAggregation.recordUnknownHosts" label="记录未知 Host（流量与请求历史）" labelExtra={renderOverrideBadge('runtime.traffic_aggregation.record_unknown_hosts')} />
                <TextField control={control} name="trafficAggregation.flushInterval" label="聚合刷新间隔" labelExtra={renderOverrideBadge('runtime.traffic_aggregation.flush_interval')} placeholder="15s" />
                <NumberField control={control} name="trafficAggregation.retentionDays" label="流量保留天数" labelExtra={renderOverrideBadge('runtime.traffic_aggregation.retention_days')} min={1} max={3650} />
                <SwitchField control={control} name="requestHistory.enabled" label="启用请求历史" labelExtra={renderOverrideBadge('runtime.request_history.enabled')} />
                <SelectField
                  control={control}
                  name="requestHistory.recordMode"
                  label="记录模式"
                  labelExtra={renderOverrideBadge('runtime.request_history.record_mode')}
                  options={[{ value: 'ErrorsOnly', label: '仅错误' }, { value: 'AllMetadata', label: '全部元数据' }]}
                />
                <NumberField control={control} name="requestHistory.retentionHours" label="历史保留小时" labelExtra={renderOverrideBadge('runtime.request_history.retention_hours')} min={1} max={8760} />
              </div>
            </TabsContent>
            <TabsContent value="acme">
              <div className="flex flex-col gap-4">
                {isPlaceholderAcmeEmail(watchedAcmeEmail) ? (
                  <Alert variant="warning">
                    <AlertTitle>请先填写真实的 ACME 账户邮箱</AlertTitle>
                    <AlertDescription>
                      当前邮箱为默认占位值或无效（Let’s Encrypt 会拒绝 <code>example.com</code> 域名）。请改为真实运维邮箱（例如 <code>ops@yourdomain.com</code>），保存后点击「滚动重启节点」生效。
                    </AlertDescription>
                  </Alert>
                ) : null}

                <div className={GRID}>
                  <TextField
                    control={control}
                    name="acme.email"
                    label="ACME 账户邮箱"
                    labelExtra={renderOverrideBadge('runtime.acme.email')}
                    placeholder="ops@yourdomain.com"
                    extra="用于向 CA 注册 ACME 账户及接收证书到期提醒"
                    rules={{
                      validate: (value: string) => {
                        const trimmed = String(value ?? '').trim();
                        if (!/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(trimmed)) return '请输入有效邮箱';
                        if (isPlaceholderAcmeEmail(trimmed)) return '不能使用 example.com 等占位域名，请填写真实邮箱';
                        return true;
                      },
                    }}
                  />
                  <div className="flex flex-col gap-1.5">
                    <FieldHeader label="ACME CA 环境" extra={renderOverrideBadge('runtime.acme.directory_url')} />
                    <Select
                      value={acmeDirPreset}
                      onValueChange={(value) => {
                        if (value === 'production') form.setValue('acme.directoryURL', ACME_PROD_DIRECTORY, { shouldDirty: true });
                        else if (value === 'staging') form.setValue('acme.directoryURL', ACME_STAGING_DIRECTORY, { shouldDirty: true });
                      }}
                    >
                      <SelectTrigger><SelectValue /></SelectTrigger>
                      <SelectContent>
                        <SelectItem value="production">Let’s Encrypt 生产环境（推荐）</SelectItem>
                        <SelectItem value="staging">Let’s Encrypt Staging（联调测试）</SelectItem>
                        <SelectItem value="custom">自定义 ACME Directory URL</SelectItem>
                      </SelectContent>
                    </Select>
                    <span className="text-xs text-muted-foreground">首次联调可先切 Staging 避免触发生产频控</span>
                  </div>
                  <TextField
                    control={control}
                    name="acme.renewBefore"
                    label="提前续期"
                    labelExtra={renderOverrideBadge('runtime.acme.renew_before')}
                    placeholder="360h"
                    extra="默认 360h（到期前 15 天自动续期），例如 168h = 7 天"
                  />
                  <TextField
                    control={control}
                    name="acme.directoryURL"
                    label="CA Directory URL"
                    placeholder={ACME_PROD_DIRECTORY}
                    className="md:col-span-3"
                    extra="选择上方环境会自动填充；也可直接输入私有 ACME CA（如 Step-CA / Pebble）的 Directory URL"
                  />
                </div>

                <details className="rounded-md border bg-muted/20 px-3 py-2.5">
                  <summary className="cursor-pointer text-sm font-medium">
                    高级 / 兼容选项：远程 Challenge Endpoint（标准单节点与多节点集群请保持留空）
                  </summary>
                  <div className="mt-3">
                    <TextField
                      control={control}
                      name="acme.keyValueEndpointURL"
                      label="远程 Challenge Endpoint（可选）"
                      labelExtra={renderOverrideBadge('runtime.acme.key_value_endpoint_url')}
                      placeholder="留空（默认使用本节点管理端口读写共享数据库）"
                      extra="标准单节点及共享 PostgreSQL 多节点集群均应留空。仅异构/旧版兼容场景才需指向同集群另一节点管理地址（不可指向节点自身）。"
                    />
                  </div>
                </details>

                <Alert variant="info">
                  <AlertTitle>ACME 配置与检测步骤（仅支持 HTTP-01）</AlertTitle>
                  <AlertDescription className="mt-1 space-y-1 text-sm">
                    <p>1. <strong>前置条件</strong>：目标域名公网 DNS（A/AAAA）已指向本网关，且公网 <strong>TCP 80 端口</strong>可访问 <code>/.well-known/acme-challenge/</code>（暂不支持 DNS-01 与 <code>*.example.com</code> 通配符证书）。</p>
                    <p>2. <strong>生效全局配置</strong>：填写上方邮箱并点击「保存本组配置」，再点击「滚动重启节点」。</p>
                    <p>3. <strong>预检与签发</strong>：前往「Host 目录」或「站点配置」打开证书管理，先点击「连通性预检」（不消耗 CA 配额），通过后再开启自动续期并申请证书。</p>
                    <div className="flex flex-wrap gap-4 pt-1">
                      <Link className="font-medium text-primary hover:underline" to="/resource/hosts">前往 Host 目录管理证书 →</Link>
                      <Link className="font-medium text-primary hover:underline" to="/systems/acme">查看 ACME 订单 →</Link>
                    </div>
                  </AlertDescription>
                </Alert>
              </div>
            </TabsContent>
            <TabsContent value="logging">
              <div className={GRID}>
                <SelectField control={control} name="observability.logLevel" label="日志级别" labelExtra={renderOverrideBadge('runtime.observability.log_level')} options={['debug', 'info', 'warn', 'error'].map(value => ({ value, label: value }))} />
                <SelectField control={control} name="observability.logFormat" label="日志格式" labelExtra={renderOverrideBadge('runtime.observability.log_format')} options={[{ value: 'json', label: 'JSON' }, { value: 'text', label: 'Text' }]} />
              </div>
            </TabsContent>
            <TabsContent value="network">
              <div className={GRID}>
                <CidrField
                  control={control}
                  name="management.allowedCIDRs"
                  label="管理端允许访问网段（每行一个 CIDR）"
                  labelExtra={renderOverrideBadge('runtime.management.allowed_cidrs')}
                  rows={3}
                  className="md:col-span-2"
                  below={accessContext ? (
                    <div className="mt-2 flex flex-col items-start gap-2">
                      <Alert variant={accessContext.clientAllowed ? 'success' : 'warning'} className="w-full">
                        <AlertTitle>{`当前请求 IP：${accessContext.clientIP}（${accessContext.clientAllowed ? '当前允许' : '当前不在允许网段'}）`}</AlertTitle>
                      </Alert>
                      <Button type="button" size="sm" variant="outline" onClick={addCurrentIP}>
                        添加当前 IP（{accessContext.clientIP.includes(':') ? '/128' : '/32'}）
                      </Button>
                      <span className="text-sm text-muted-foreground">服务端按 TCP 对端地址识别客户端；反向代理场景下这里显示的是代理地址。</span>
                    </div>
                  ) : null}
                />
                <div className="flex flex-col gap-4">
                  <CidrField
                    control={control}
                    name="listeners.proxyProtocol.trustedCIDRs"
                    label="PROXY 信任网段（每行一个 CIDR）"
                    labelExtra={renderOverrideBadge('runtime.listeners.proxy_protocol.trusted_cidrs')}
                    rows={4}
                  />
                  <TextField
                    control={control}
                    name="listeners.proxyProtocol.headerTimeout"
                    label="PROXY 协议头超时"
                    labelExtra={renderOverrideBadge('runtime.listeners.proxy_protocol.header_timeout')}
                    placeholder="30s"
                  />
                </div>
                <div className="md:col-span-3 border-t pt-4">
                  <div className="mb-3 flex items-center justify-between">
                    <span className="text-sm font-medium">七层代理 / CDN 真实 IP 透传</span>
                    {renderOverrideBadge('runtime.proxy.real_ip')}
                  </div>
                  <div className={GRID}>
                    <TextField
                      control={control}
                      name="proxy.realIP.header"
                      label="真实 IP 请求头"
                      placeholder="CF-Connecting-IP"
                      extra="仅当直连来源命中下方信任网段时才读取该请求头（如 Cloudflare 的 CF-Connecting-IP）"
                    />
                    <SwitchField
                      control={control}
                      name="proxy.realIP.recursive"
                      label="递归解析（跳过信任网段）"
                    />
                    <CidrField
                      control={control}
                      name="proxy.realIP.trustedCIDRs"
                      label="七层代理 / CDN 真实 IP 信任网段（每行一个 CIDR，留空禁用）"
                      rows={6}
                      className="md:col-span-3"
                      below={(
                        <div className="mt-2 flex flex-wrap items-center gap-2">
                          <Button type="button" size="sm" variant="outline" onClick={fillCloudflareCIDRs}>
                            填入 Cloudflare 官方网段
                          </Button>
                          <span className="text-sm text-muted-foreground">
                            非信任来源（如灰云直连域名）会自动忽略伪造的请求头；命中时将自动修正发往上游的 X-Forwarded-For、黑白名单与请求日志 IP。
                          </span>
                        </div>
                      )}
                    />
                  </div>
                </div>
              </div>
            </TabsContent>
            <TabsContent value="advanced">
              <div className="flex flex-col gap-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <Input
                    className="max-w-sm"
                    placeholder="按 Key 筛选（如 security、upgrade、config_sync）"
                    value={advancedFilter}
                    onChange={event => setAdvancedFilter(event.target.value)}
                  />
                  <span className="text-xs text-muted-foreground">仅建议高级运维调整；对象/数组类型按 JSON 编辑。</span>
                </div>
                <div className="overflow-x-auto rounded-md border">
                  <table className="w-full text-sm">
                    <thead className="border-b bg-muted/40 text-left text-xs text-muted-foreground">
                      <tr>
                        <th className="px-3 py-2">Key</th>
                        <th className="px-3 py-2">类型</th>
                        <th className="px-3 py-2">当前生效值</th>
                        <th className="px-3 py-2">默认值</th>
                        <th className="px-3 py-2 text-right">操作</th>
                      </tr>
                    </thead>
                    <tbody className="divide-y">
                      {advancedSpecs.map(spec => {
                        const effectiveVal = getByPath(runtime?.config, spec.path);
                        const isOverridden = Boolean(overrides[spec.key]);
                        const isEditing = editingKey === spec.key;
                        return (
                          <tr key={spec.key} className="align-top">
                            <td className="px-3 py-2 font-mono text-xs">
                              <div className="flex items-center gap-1.5">
                                <span>{spec.key}</span>
                                {isOverridden ? <Badge variant="secondary">已自定义</Badge> : null}
                              </div>
                            </td>
                            <td className="px-3 py-2 text-xs text-muted-foreground">{spec.valueType}</td>
                            <td className="px-3 py-2 font-mono text-xs">
                              {isEditing ? (
                                <Input
                                  value={editingRaw}
                                  onChange={event => setEditingRaw(event.target.value)}
                                  className="h-8 font-mono text-xs"
                                />
                              ) : (
                                <span className="break-all">{formatSpecValue(effectiveVal)}</span>
                              )}
                            </td>
                            <td className="px-3 py-2 font-mono text-xs text-muted-foreground break-all">{formatSpecValue(spec.default)}</td>
                            <td className="px-3 py-2 text-right whitespace-nowrap">
                              {isEditing ? (
                                <span className="inline-flex items-center gap-1.5">
                                  <Button type="button" size="sm" loading={loading} onClick={() => void saveAdvancedKey(spec)}>保存</Button>
                                  <Button type="button" size="sm" variant="outline" onClick={() => setEditingKey(null)}>取消</Button>
                                </span>
                              ) : (
                                <span className="inline-flex items-center gap-1.5">
                                  <Button
                                    type="button"
                                    size="sm"
                                    variant="outline"
                                    onClick={() => { setEditingKey(spec.key); setEditingRaw(formatSpecValue(effectiveVal)); }}
                                  >
                                    编辑
                                  </Button>
                                  {isOverridden ? (
                                    <Button type="button" size="sm" variant="outline" disabled={loading} onClick={() => void resetSingleKey(spec.key)}>
                                      恢复默认
                                    </Button>
                                  ) : null}
                                </span>
                              )}
                            </td>
                          </tr>
                        );
                      })}
                      {advancedSpecs.length === 0 ? (
                        <tr>
                          <td colSpan={5} className="px-3 py-6 text-center text-muted-foreground">没有匹配的高级参数</td>
                        </tr>
                      ) : null}
                    </tbody>
                  </table>
                </div>
              </div>
            </TabsContent>
          </Tabs>
        </form>
      </Form>
    </SectionCard>
  );
};

const SmtpSettings: React.FC = () => {
  const form = useForm<FormValues>({
    defaultValues: { enabled: false, host: '', port: 25, useSsl: true, userName: '', password: '', fromEmail: '', fromName: '' },
  });
  const [loading, setLoading] = useState(false);
  const [testing, setTesting] = useState(false);
  const [testEmail, setTestEmail] = useState('');

  useEffect(() => {
    void getSmtpSetting().then(rsp => {
      if (rsp.code === 200) {
        form.reset({
          enabled: rsp.data?.enabled ?? false,
          host: rsp.data?.host ?? '',
          port: rsp.data?.port ?? 25,
          useSsl: rsp.data?.useSsl ?? true,
          userName: rsp.data?.userName ?? '',
          password: rsp.data?.password ?? '',
          fromEmail: rsp.data?.fromEmail ?? '',
          fromName: rsp.data?.fromName ?? '',
        });
        setTestEmail(rsp.data?.fromEmail ?? '');
      }
    });
  }, []);

  const save = async () => {
    setLoading(true);
    try {
      const rsp = await saveSmtpSetting(form.getValues() as SmtpSettings);
      if (rsp.code === 200) notifySuccess('通知设置已保存');
    } finally {
      setLoading(false);
    }
  };

  const test = async () => {
    setTesting(true);
    try {
      const rsp = await testSendSmtpSetting({ email: testEmail });
      if (rsp.code === 200) notifySuccess('测试邮件发送成功');
    } finally {
      setTesting(false);
    }
  };

  const values = form.control;

  return (
    <SectionCard title="SMTP 发信服务" description="用于密码恢复和系统通知。">
      <Form {...form} layout="vertical">
        <form className="flex flex-col gap-4" onSubmit={(event) => { event.preventDefault(); void save(); }} noValidate>
          <SwitchField control={values} name="enabled" label="启用 SMTP" />
          <div className="grid grid-cols-1 gap-4 md:grid-cols-3">
            <TextField control={values} name="host" label="SMTP Host" className="md:col-span-2" />
            <NumberField control={values} name="port" label="SMTP Port" min={1} max={65535} />
          </div>
          <SwitchField control={values} name="useSsl" label="使用 SSL" />
          <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
            <TextField control={values} name="userName" label="用户名" />
            <TextField control={values} name="password" label="密码" type="password" />
            <TextField control={values} name="fromEmail" label="发件人邮箱" />
            <TextField control={values} name="fromName" label="发件人名称" />
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <Button type="submit" loading={loading}>保存通知设置</Button>
            <Input className="w-64" placeholder="测试收件邮箱" value={testEmail} onChange={event => setTestEmail(event.target.value)} aria-label="测试收件邮箱" />
            <Button type="button" variant="outline" loading={testing} onClick={() => void test()}>发送测试邮件</Button>
          </div>
        </form>
      </Form>
    </SectionCard>
  );
};

const Nodes: React.FC = () => {
  const [rows, setRows] = useState<GatewayNode[]>([]);
  const [loading, setLoading] = useState(false);
  const [keyword, setKeyword] = useState('');
  const [statusFilter, setStatusFilter] = useState<string | undefined>(undefined);
  const [selectedNode, setSelectedNode] = useState<GatewayNode | null>(null);
  const [guideOpen, setGuideOpen] = useState(false);
  const [runtimeStatus, setRuntimeStatus] = useState<any>(null);
  const [disableReason, setDisableReason] = useState('operator request');
  const reasonRef = useRef('operator request');
  reasonRef.current = disableReason;

  const load = useCallback(async (options?: { silent?: boolean; keyword?: string; status?: string }) => {
    if (!options?.silent) setLoading(true);
    try {
      const kw = (options && 'keyword' in options ? options.keyword : keyword)?.trim() || undefined;
      const st = options && 'status' in options ? options.status : statusFilter;
      const reqOptions = { ignoreGlobalError: Boolean(options?.silent) };
      const [response, statusRes] = await Promise.all([
        searchGatewayNodes({ pageIndex: 1, pageSize: 200, keyword: kw, status: st }, reqOptions),
        getRuntimeSettingStatus(reqOptions),
      ]);
      if (response.code === 200) {
        const records = response.data.records ?? [];
        setRows(records);
        setSelectedNode((prev) => (prev ? (records.find((item) => item.nodeId === prev.nodeId) ?? prev) : null));
      }
      if (statusRes.code === 200) setRuntimeStatus(statusRes.data);
    } catch {
      if (!options?.silent) {
        // 非静默请求已由全局请求层提示错误
      }
    } finally {
      if (!options?.silent) setLoading(false);
    }
  }, [keyword, statusFilter]);

  useEffect(() => { void load(); }, [statusFilter]);

  const hasTransitioning = useMemo(
    () => rows.some((row) =>
      row.status === 'draining'
      || row.restartGeneration !== row.observedRestartGeneration
      || row.reloadGeneration !== row.observedReloadGeneration,
    ),
    [rows],
  );

  useEffect(() => {
    const interval = hasTransitioning ? 3000 : 10000;
    const timer = window.setInterval(() => { void load({ silent: true }); }, interval);
    return () => window.clearInterval(timer);
  }, [hasTransitioning, load]);

  const summary = useMemo(() => {
    let online = 0;
    let stale = 0;
    let draining = 0;
    let disabled = 0;
    let syncErrors = 0;
    const revisions = new Set<string>();
    for (const node of rows) {
      if (node.status === 'active') {
        if (node.stale) stale++;
        else online++;
        if (node.appliedRevision) revisions.add(node.appliedRevision);
      } else if (node.status === 'draining') {
        draining++;
      } else if (node.status === 'disabled') {
        disabled++;
      }
      if (node.lastSnapshotError) syncErrors++;
    }
    return { total: rows.length, online, stale, draining, disabled, syncErrors, revisionConsistent: revisions.size <= 1 };
  }, [rows]);

  const runAction = async (promise: Promise<any>, message: string) => {
    const rsp = await promise;
    if (rsp?.code && rsp.code !== 200) {
      if (rsp.msg || rsp.errMsg) notifyError(rsp.msg || rsp.errMsg);
      return;
    }
    notifySuccess(message);
    await load();
  };

  const confirmRestartNode = (node: GatewayNode) => {
    void confirm({
      title: `重启节点 ${node.displayName || node.nodeId}？`,
      description: '节点将先排空现有业务连接（drain），再重启进程以加载最新运行参数。单节点集群期间会有短暂中断。',
      confirmText: '确认重启',
      onConfirm: () => runAction(restartGatewayNode(node.nodeId), '节点重启已排队'),
    });
  };

  const confirmDisableNode = (node: GatewayNode) => {
    setDisableReason('operator request');
    void confirmDanger({
      title: `禁用节点 ${node.displayName || node.nodeId}？`,
      description: '禁用后该节点将立即停止承载业务流量与 ACME 任务。当前不支持在线重新启用，如需恢复请先删除该节点记录并重启目标服务器上的 yaginx 服务。',
      confirmText: '确认禁用',
      cancelText: '取消',
      onConfirm: () => runAction(disableGatewayNode(node.nodeId, reasonRef.current.trim() || 'operator request'), '节点已禁用'),
    });
  };

  const confirmDeleteNode = (node: GatewayNode) => {
    void confirmDanger({
      title: `删除节点记录 ${node.displayName || node.nodeId}？`,
      description: '将从控制面清理该离线/已禁用节点的注册信息；若目标服务器仍在运行并连接同一数据库，重启服务后会重新自动注册。',
      confirmText: '确认删除',
      cancelText: '取消',
      onConfirm: () => runAction(deleteGatewayNode(node.nodeId), '节点已删除'),
    });
  };

  const copyText = async (text: string, label: string) => {
    try {
      await navigator.clipboard.writeText(text);
      notifySuccess(`已复制${label}`);
    } catch {
      notifyError('复制失败，请手动选中复制');
    }
  };

  const renderNodeStatus = (node: GatewayNode) => {
    if (node.status === 'active' && node.stale) {
      return <Badge variant="destructive">心跳超时</Badge>;
    }
    const textMap: Record<GatewayNode['status'], string> = {
      active: '在线',
      draining: '排空中',
      disabled: '已禁用',
    };
    return <Badge variant={statusVariant[node.status]}>{textMap[node.status] ?? node.status}</Badge>;
  };

  const columns = useMemo<ColumnDef<GatewayNode, unknown>[]>(() => [
    {
      accessorKey: 'displayName',
      header: '节点',
      cell: ({ row }) => {
        const node = row.original;
        return (
          <button
            type="button"
            className="flex flex-col text-left hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring rounded"
            onClick={() => setSelectedNode(node)}
          >
            <strong>{node.displayName || '未命名节点'}</strong>
            <small className="font-mono text-muted-foreground">{node.nodeId}</small>
          </button>
        );
      },
      meta: { minWidth: 220 },
    },
    { accessorKey: 'status', header: '状态', cell: ({ row }) => renderNodeStatus(row.original) },
    { accessorKey: 'nodeNumber', header: '编号', cell: ({ row }) => row.original.nodeNumber ?? '—' },
    { accessorKey: 'softwareVersion', header: '版本', cell: ({ row }) => row.original.softwareVersion || '—' },
    {
      id: 'sync',
      header: '配置同步',
      meta: { minWidth: 180 },
      cell: ({ row }) => {
        const node = row.original;
        const pendingReload = node.reloadGeneration !== node.observedReloadGeneration;
        return (
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="font-mono text-xs">Rev {node.appliedRevision || '—'}</span>
            {pendingReload ? <Badge variant="warning">待 Reload</Badge> : null}
            {node.lastSnapshotError ? (
              <Tooltip>
                <TooltipTrigger asChild>
                  <span><Badge variant="destructive">同步失败</Badge></span>
                </TooltipTrigger>
                <TooltipContent className="max-w-sm break-all">{node.lastSnapshotError}</TooltipContent>
              </Tooltip>
            ) : null}
          </div>
        );
      },
    },
    {
      id: 'restart',
      header: '重启状态',
      cell: ({ row }) => {
        const pending = row.original.restartGeneration !== row.original.observedRestartGeneration;
        return pending ? <Badge variant="warning">待重启</Badge> : <span className="text-muted-foreground">正常</span>;
      },
    },
    {
      accessorKey: 'lastHeartbeatAt',
      header: '最近心跳',
      cell: ({ row }) => (
        <span className={row.original.stale ? 'text-destructive font-medium' : undefined}>
          {formatUnixTime(row.original.lastHeartbeatAt)}
        </span>
      ),
    },
    {
      id: 'actions',
      header: '操作',
      meta: { sticky: 'end' },
      cell: ({ row }) => {
        const node = row.original;
        return (
          <span className="flex items-center gap-2 whitespace-nowrap">
            <Button size="sm" variant="outline" onClick={() => setSelectedNode(node)}>详情</Button>
            {node.status === 'active' && !node.stale ? (
              <Button size="sm" variant="outline" onClick={() => void runAction(reloadGatewayNode(node.nodeId), '节点 reload 已请求')}>Reload</Button>
            ) : null}
            {node.status === 'active' ? (
              <Button size="sm" variant="outline" onClick={() => confirmRestartNode(node)}>重启</Button>
            ) : null}
            {node.status === 'active' ? (
              <Button size="sm" variant="destructive-outline" onClick={() => confirmDisableNode(node)}>禁用</Button>
            ) : null}
            {(node.status === 'disabled' || node.stale) ? (
              <Button size="sm" variant="destructive-outline" onClick={() => confirmDeleteNode(node)}>删除</Button>
            ) : null}
          </span>
        );
      },
    },
    // eslint-disable-next-line react-hooks/exhaustive-deps
  ], [load]);

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center justify-between gap-2 rounded-md border bg-muted/20 px-4 py-3 text-sm">
        <div className="flex flex-wrap items-center gap-2">
          <Badge variant="success">在线 {summary.online}</Badge>
          {summary.stale > 0 ? <Badge variant="destructive">心跳超时 {summary.stale}</Badge> : null}
          {summary.draining > 0 ? <Badge variant="warning">排空中 {summary.draining}</Badge> : null}
          {summary.disabled > 0 ? <Badge variant="secondary">已禁用 {summary.disabled}</Badge> : null}
          {summary.syncErrors > 0 ? <Badge variant="destructive">配置同步异常 {summary.syncErrors}</Badge> : null}
          {summary.online > 1 ? (
            <Badge variant={summary.revisionConsistent ? 'success' : 'warning'}>
              {summary.revisionConsistent ? '配置 Revision 一致' : '节点 Revision 不一致'}
            </Badge>
          ) : null}
          {runtimeStatus?.pendingRestart ? (
            <Badge variant="warning">存在待应用运行参数</Badge>
          ) : null}
        </div>
        <div className="flex flex-wrap items-center gap-2">
          <Button type="button" size="sm" variant="outline" asChild>
            <Link to="/systems/runtime">运行配置</Link>
          </Button>
          <Button type="button" size="sm" onClick={() => setGuideOpen(true)}>
            接入新节点指南
          </Button>
        </div>
      </div>

      <SectionCard
        title="节点列表"
        description="所有连接同一 PostgreSQL 数据库的 Yaginx 节点启动后会自动注册并同步配置（每 10 秒自动刷新；节点状态变更时每 3 秒刷新）。"
      >
        <DataToolbar
          actions={(
            <div className="flex items-center gap-2">
              <Button type="button" variant="outline" loading={loading} onClick={() => void load()}>刷新</Button>
            </div>
          )}
        >
          <Input
            className="w-64"
            placeholder="按主机名或指纹搜索"
            aria-label="搜索节点"
            value={keyword}
            onChange={(e) => setKeyword(e.target.value)}
            onKeyDown={(e) => { if (e.key === 'Enter') void load({ keyword: e.currentTarget.value }); }}
          />
          <Select
            value={statusFilter ?? ''}
            onValueChange={(value) => setStatusFilter(value || undefined)}
          >
            <SelectTrigger aria-label="节点状态筛选" className="w-[140px]">
              <SelectValue placeholder="全部状态" />
              {statusFilter ? <SelectClearButton aria-label="清除状态筛选" onClear={() => setStatusFilter(undefined)} /> : null}
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="active">在线 / active</SelectItem>
              <SelectItem value="draining">排空中 / draining</SelectItem>
              <SelectItem value="disabled">已禁用 / disabled</SelectItem>
            </SelectContent>
          </Select>
          <Button type="button" variant="outline" onClick={() => void load()}>查询</Button>
        </DataToolbar>
        <DataTable columns={columns} data={rows} getRowId={(row) => row.nodeId} loading={loading} showPagination pageSizeOptions={[10, 20, 50]} />
      </SectionCard>

      <Sheet open={Boolean(selectedNode)} onOpenChange={(open) => { if (!open) setSelectedNode(null); }}>
        <SheetContent className="w-full overflow-y-auto sm:max-w-[560px]">
          <SheetHeader>
            <SheetTitle>{selectedNode ? `节点详情 · ${selectedNode.displayName || '未命名节点'}` : '节点详情'}</SheetTitle>
            <SheetDescription>查看节点标识、心跳、配置同步与重启代次等诊断信息。</SheetDescription>
          </SheetHeader>
          {selectedNode ? (
            <div className="mt-4 flex flex-col gap-4">
              {selectedNode.lastSnapshotError ? (
                <Alert variant="destructive">
                  <AlertTitle>最近一次配置快照同步失败（已回退 LKG）</AlertTitle>
                  <AlertDescription className="mt-1 break-all font-mono text-xs">{selectedNode.lastSnapshotError}</AlertDescription>
                </Alert>
              ) : null}
              {selectedNode.stale ? (
                <Alert variant="warning">
                  <AlertTitle>节点心跳已超时</AlertTitle>
                  <AlertDescription>请检查目标服务器的 yaginx.service 进程状态及 PostgreSQL 网络连通性。</AlertDescription>
                </Alert>
              ) : null}
              <Descriptions
                bordered
                column={1}
                items={[
                  { key: 'status', label: '当前状态', children: renderNodeStatus(selectedNode) },
                  { key: 'nodeId', label: 'Node ID', children: <span className="font-mono text-xs break-all">{selectedNode.nodeId}</span> },
                  { key: 'nodeNumber', label: '节点编号', children: selectedNode.nodeNumber ?? '—' },
                  { key: 'version', label: '软件版本 / Git SHA', children: <span className="font-mono text-xs">{selectedNode.softwareVersion || '—'} {selectedNode.gitSha ? `(${selectedNode.gitSha.slice(0, 12)})` : ''}</span> },
                  { key: 'fingerprint', label: '机器指纹 (SHA-256)', children: <span className="font-mono text-xs break-all">{selectedNode.machineFingerprint || '—'}</span> },
                  { key: 'reason', label: '状态原因', children: selectedNode.stateReason || '—' },
                  { key: 'revision', label: '已应用配置 Revision', children: <span className="font-mono text-xs">{selectedNode.appliedRevision || '—'}</span> },
                  { key: 'reload', label: 'Reload 代次 (目标 / 已观察)', children: <span className="font-mono text-xs">{selectedNode.reloadGeneration} / {selectedNode.observedReloadGeneration}</span> },
                  { key: 'restart', label: '重启代次 (目标 / 已观察)', children: <span className="font-mono text-xs">{selectedNode.restartGeneration} / {selectedNode.observedRestartGeneration}</span> },
                  { key: 'heartbeat', label: '最近心跳时间', children: formatUnixTime(selectedNode.lastHeartbeatAt) },
                  { key: 'snapshot', label: '最近快照同步时间', children: formatUnixTime(selectedNode.lastSnapshotAt) },
                  { key: 'drain', label: '开始排空时间', children: formatUnixTime(selectedNode.drainStartedAt) },
                  { key: 'disabled', label: '禁用时间', children: formatUnixTime(selectedNode.disabledAt) },
                  { key: 'created', label: '首次注册时间', children: formatUnixTime(selectedNode.createdAt) },
                ]}
              />
            </div>
          ) : null}
        </SheetContent>
      </Sheet>

      <Sheet open={guideOpen} onOpenChange={setGuideOpen}>
        <SheetContent className="w-full overflow-y-auto sm:max-w-[640px]">
          <SheetHeader>
            <SheetTitle>接入新集群节点指南</SheetTitle>
            <SheetDescription>Yaginx 集群基于共享 PostgreSQL 15+ 自动发现，无需在控制台手动录入服务器 IP。</SheetDescription>
          </SheetHeader>
          <div className="mt-4 flex flex-col gap-4 text-sm">
            <Alert variant="info">
              <AlertTitle>两层配置边界</AlertTitle>
              <AlertDescription className="mt-1 space-y-1">
                <p><strong>本地配置（/etc/yaginx/config.json）</strong>：仅包含数据库连接 <code>database.dsn</code>、监听端口 <code>ports</code>、HTTP/3 开关等单机参数。</p>
                <p><strong>集群共享配置（控制台「运行配置」）</strong>：代理超时、ACME 邮箱与 CA、日志级别、管理网段、站点与证书等均存于 PostgreSQL，新节点接入后自动同步。</p>
              </AlertDescription>
            </Alert>

            <div className="space-y-2">
              <div className="flex items-center justify-between">
                <h4 className="font-medium">1. 在新服务器准备最小 /etc/yaginx/config.json</h4>
                <Button type="button" size="sm" variant="outline" onClick={() => void copyText(CLUSTER_NODE_CONFIG_EXAMPLE, '配置模板')}>复制模板</Button>
              </div>
              <pre className="overflow-x-auto rounded-md border bg-muted/40 p-3 font-mono text-xs leading-relaxed">
                {CLUSTER_NODE_CONFIG_EXAMPLE}
              </pre>
              <p className="text-xs text-muted-foreground">将 <code>&lt;PASSWORD&gt;</code> 与 <code>&lt;PG_HOST&gt;</code> 替换为当前集群共享的 PostgreSQL 凭据与地址，文件权限保持 <code>0600 root:root</code>。</p>
            </div>

            <div className="space-y-2">
              <div className="flex items-center justify-between">
                <h4 className="font-medium">2. 启动前自检与上线命令</h4>
                <Button
                  type="button"
                  size="sm"
                  variant="outline"
                  onClick={() => void copyText('sudo yaginx doctor --check-db\nsudo systemctl enable --now yaginx\ncurl -fsS http://127.0.0.1:9090/health/ready', '检测命令')}
                >
                  复制命令
                </Button>
              </div>
              <pre className="overflow-x-auto rounded-md border bg-muted/40 p-3 font-mono text-xs leading-relaxed">
{`# 校验本机 JSON 配置与 PostgreSQL 15+ 连通性
sudo yaginx doctor --check-db

# 启动服务（自动生成 Node ID 并注册为在线状态）
sudo systemctl enable --now yaginx

# 验证节点就绪探针（按实际管理端口调整）
curl -fsS http://127.0.0.1:9090/health/ready`}
              </pre>
            </div>

            <div className="space-y-1 text-xs text-muted-foreground">
              <p>• 新节点启动后约 5 秒内会出现在本页「节点列表」中，自动分配唯一节点编号并同步当前站点快照与证书。</p>
              <p>• 若使用公网负载均衡器（L4/L7）分发流量，请确保将业务 80/443 端口指向集群各节点，并在「运行配置 → 访问网段」配置好 PROXY Protocol 或七层真实 IP 信任网段。</p>
            </div>
          </div>
        </SheetContent>
      </Sheet>
    </div>
  );
};

export type SystemSettingSection = 'runtime' | 'nodes' | 'notifications';

export const SystemSetting: React.FC<{ section?: SystemSettingSection }> = ({ section = 'runtime' }) => {
  const pageMeta = section === 'nodes'
    ? { title: '节点与发布', description: '查看集群节点健康状态、配置同步情况，并执行 reload、重启、禁用和清理操作。' }
    : section === 'notifications'
      ? { title: '通知', description: '配置密码恢复和系统通知使用的 SMTP 服务。' }
      : { title: '运行配置', description: '管理所有在线节点共享的运行参数。' };
  return (
    <WorkbenchPage eyebrow="SYSTEM / CONTROL PLANE" title={pageMeta.title} description={pageMeta.description}>
      {section === 'nodes' ? <Nodes /> : section === 'notifications' ? <SmtpSettings /> : <RuntimeSettings />}
    </WorkbenchPage>
  );
};

export default SystemSetting;
