import {
  cancelACMEOrder,
  getACMEOrderLogs,
  getACMEOrders,
  retryACMEOrder,
  type ACMEOrder,
  type ACMEOrderLog,
} from '@/api/acme';
import {
  webDomainCertificateStatus,
  webDomainGetByName,
  webDomainPreflightCertificate,
  webDomainRequestCertificate,
  webDomainUpsert,
  type AcmePreflightResult,
  type AcmeStatusResult,
  type DomainListItem,
} from '@/api/website';
import { confirmDanger } from '@/ui/confirmAction';
import { MonAlert } from '@/ui/monParts';
import { notifyError, notifySuccess } from '@/ui/notify';
import { acmeOrdersPath } from '@/utils/analyticsLinks';
import {
  Badge,
  Button,
  Card,
  CardContent,
  CardHeader,
  CardTitle,
  Descriptions,
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
  Switch,
  toast,
} from '@modra/react';
import React, { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react';
import { Link } from 'react-router-dom';

export interface CertificateTargetHost {
  hostname: string;
  role?: 'primary' | 'alias';
  autoRenew?: boolean | null;
  /** False when the host is not bound to any website (read-only ACME config). */
  bound?: boolean;
}

export interface CertificateManagerDialogProps {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title?: string;
  hosts: CertificateTargetHost[];
  onChanged?: () => void;
}

type BadgeVariant = 'default' | 'secondary' | 'success' | 'warning' | 'destructive' | 'info' | 'outline';

const ORDER_STATUS_META: Record<string, { variant: BadgeVariant; text: string }> = {
  pending: { variant: 'warning', text: '等待处理' },
  locked: { variant: 'warning', text: '申请中' },
  authorizing: { variant: 'warning', text: '验证中' },
  finalizing: { variant: 'warning', text: '签发中' },
  retry_wait: { variant: 'warning', text: '等待重试' },
  valid: { variant: 'success', text: '已完成' },
  failed: { variant: 'destructive', text: '失败' },
  canceled: { variant: 'secondary', text: '已取消' },
};

const CANCELABLE_STATUSES = new Set(['pending', 'locked', 'authorizing', 'finalizing', 'retry_wait']);
const RETRYABLE_STATUSES = new Set(['failed', 'canceled', 'retry_wait']);
const PREFLIGHT_CHECK_LABELS: Record<string, string> = {
  config: '全局配置与邮箱',
  domain: '域名格式校验',
  kv: 'Challenge KV 存储',
  dns: '公网 DNS 解析',
  http01: 'HTTP-01 (80 端口) 探活',
};

const normalizeHost = (value: string) => value.trim().toLowerCase().replace(/\.+$/, '');

const formatDateTime = (value?: string | null): string => {
  if (!value) return '—';
  const parsed = new Date(value);
  if (Number.isNaN(parsed.getTime())) return '—';
  return parsed.toLocaleString();
};

const extractErrorMessage = (reason: unknown, fallback: string): string => {
  if (reason instanceof Error && reason.message) return reason.message;
  if (reason && typeof reason === 'object') {
    const obj = reason as { reason?: unknown; errMsg?: unknown; message?: unknown };
    if (typeof obj.reason === 'string' && obj.reason.trim()) return obj.reason;
    if (typeof obj.errMsg === 'string' && obj.errMsg.trim()) return obj.errMsg;
    if (typeof obj.message === 'string' && obj.message.trim()) return obj.message;
  }
  return fallback;
};

const isAbortError = (reason: unknown): boolean =>
  (reason instanceof DOMException && reason.name === 'AbortError') ||
  (reason instanceof Error && reason.name === 'AbortError');

const certificateRequestOutcome = (data: { status: string; message: string }) => {
  const outcome: Record<string, { type: 'success' | 'info' | 'error'; message: string }> = {
    issued: { type: 'success', message: '证书申请成功' },
    already_valid: { type: 'info', message: '证书已有效，无需重新申请' },
    lock_busy: { type: 'info', message: '该域名正在被其他节点处理，请稍后重试' },
    order_in_progress: { type: 'info', message: '该域名已有一次申请正在进行中' },
    disabled: { type: 'info', message: data.message || '请先开启自动续期开关' },
    permanent_failure: { type: 'error', message: data.message || '证书申请失败' },
    temporary_failure: { type: 'error', message: data.message || '证书申请暂时失败，稍后会自动重试' },
    invalid_domain: { type: 'error', message: data.message || '域名格式无效' },
  };
  return outcome[data.status] ?? { type: 'info' as const, message: data.message || '已提交申请' };
};

const renderCertificateBadge = (status: AcmeStatusResult | null, loading: boolean) => {
  if (loading && !status) return <Badge variant="secondary">读取中…</Badge>;
  const cert = status?.certificate;
  if (!cert?.exists) return <Badge variant="secondary">未发现证书</Badge>;
  if (cert.validity === 'valid') {
    const variant: BadgeVariant = !cert.isActive
      ? 'warning'
      : cert.remainingDays <= 7
        ? 'destructive'
        : cert.remainingDays <= 30
          ? 'warning'
          : 'success';
    const suffix = cert.isActive ? '' : ' · 未激活';
    return <Badge variant={variant}>证书有效 · 剩余 {Math.max(0, cert.remainingDays)} 天{suffix}</Badge>;
  }
  return <Badge variant="destructive">{cert.validity === 'expired' ? '证书已过期' : '证书尚未生效'}</Badge>;
};

export const CertificateManagerDialog: React.FC<CertificateManagerDialogProps> = ({
  open,
  onOpenChange,
  title,
  hosts,
  onChanged,
}) => {
  const autoRenewSwitchId = useId();
  const uniqueHosts = useMemo(() => {
    const seen = new Set<string>();
    const list: CertificateTargetHost[] = [];
    for (const item of hosts) {
      const key = normalizeHost(item.hostname);
      if (!key || seen.has(key)) continue;
      seen.add(key);
      list.push({ ...item, hostname: key });
    }
    return list;
  }, [hosts]);

  const [selectedHost, setSelectedHost] = useState('');
  const activeHost = useMemo(() => {
    if (selectedHost && uniqueHosts.some((item) => item.hostname === selectedHost)) return selectedHost;
    return uniqueHosts[0]?.hostname ?? '';
  }, [selectedHost, uniqueHosts]);

  const activeHostMeta = useMemo(
    () => uniqueHosts.find((item) => item.hostname === activeHost),
    [uniqueHosts, activeHost],
  );
  const isBound = activeHostMeta?.bound !== false;

  const [status, setStatus] = useState<AcmeStatusResult | null>(null);
  const [domainRecord, setDomainRecord] = useState<DomainListItem | null>(null);
  const [autoRenew, setAutoRenew] = useState<boolean>(false);
  const [orders, setOrders] = useState<ACMEOrder[]>([]);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const [togglingAuto, setTogglingAuto] = useState(false);
  const [requesting, setRequesting] = useState(false);
  const [preflighting, setPreflighting] = useState(false);
  const [preflightReport, setPreflightReport] = useState<AcmePreflightResult | null>(null);
  const [preflightError, setPreflightError] = useState('');
  const [busyOrderId, setBusyOrderId] = useState<string | null>(null);
  const [expandedOrderId, setExpandedOrderId] = useState<string | null>(null);
  const [orderLogs, setOrderLogs] = useState<Record<string, ACMEOrderLog[]>>({});
  const [orderLogErrors, setOrderLogErrors] = useState<Record<string, string>>({});
  const [loadingLogsFor, setLoadingLogsFor] = useState<string | null>(null);

  const wasOpenRef = useRef(false);
  const requestSeqRef = useRef(0);
  const abortRef = useRef<AbortController | null>(null);
  const openRef = useRef(open);
  openRef.current = open;
  const activeHostRef = useRef(activeHost);
  activeHostRef.current = activeHost;
  const isBoundRef = useRef(isBound);
  isBoundRef.current = isBound;
  const requestingRef = useRef(false);
  const forceConfirmOpenRef = useRef(false);
  const inProgressRef = useRef(false);
  inProgressRef.current = Boolean(status?.acmeOrder?.isInProgress);

  const mutationInFlight = togglingAuto || requesting || Boolean(busyOrderId);

  const clearHostViewState = useCallback(() => {
    setStatus(null);
    setDomainRecord(null);
    setOrders([]);
    setError('');
    setPreflightReport(null);
    setPreflightError('');
    setExpandedOrderId(null);
    setOrderLogs({});
    setOrderLogErrors({});
    setLoadingLogsFor(null);
  }, []);

  useEffect(() => {
    if (open && !wasOpenRef.current) {
      setSelectedHost(uniqueHosts[0]?.hostname ?? '');
      clearHostViewState();
    } else if (!open && wasOpenRef.current) {
      abortRef.current?.abort();
      clearHostViewState();
    }
    wasOpenRef.current = open;
  }, [open, uniqueHosts, clearHostViewState]);

  const loadHostData = useCallback(async (hostname: string, silent = false) => {
    if (!hostname) return;
    if (!silent) {
      abortRef.current?.abort();
      abortRef.current = new AbortController();
      setLoading(true);
      setError('');
    }
    const signal = abortRef.current?.signal;
    const seq = ++requestSeqRef.current;
    const requestOptions = { ignoreGlobalError: true, signal };

    try {
      const [statusRes, domainRes, ordersRes] = await Promise.all([
        webDomainCertificateStatus({ name: hostname }, requestOptions),
        webDomainGetByName({ name: hostname }, requestOptions).catch((err) => {
          if (isAbortError(err)) throw err;
          return { code: 404, data: null, errMsg: '' };
        }),
        getACMEOrders({ domain: hostname, exact: true, pageIndex: 1, pageSize: 5 }, requestOptions).catch((err) => {
          if (isAbortError(err)) throw err;
          return { code: 500, data: undefined, errMsg: '' };
        }),
      ]);
      if (seq !== requestSeqRef.current || activeHostRef.current !== hostname) return;

      if (statusRes.code === 200 && statusRes.data) {
        setStatus(statusRes.data);
      } else if (!silent) {
        setStatus(null);
        setError(statusRes.errMsg || '无法读取证书状态，请稍后重试。');
      }

      if (domainRes.code === 200 && domainRes.data) {
        setDomainRecord(domainRes.data);
        setAutoRenew(Boolean(domainRes.data.autoRequestCertificate));
      } else {
        setDomainRecord(null);
        setAutoRenew(typeof activeHostMeta?.autoRenew === 'boolean' ? activeHostMeta.autoRenew : false);
      }

      if (ordersRes.code === 200 && ordersRes.data) {
        setOrders(ordersRes.data.records ?? []);
      } else if (!silent) {
        setOrders([]);
      }
    } catch (reason) {
      if (isAbortError(reason) || seq !== requestSeqRef.current || activeHostRef.current !== hostname) return;
      if (!silent) {
        setStatus(null);
        setOrders([]);
        setError(extractErrorMessage(reason, '加载证书信息失败'));
      }
    } finally {
      if (seq === requestSeqRef.current) setLoading(false);
    }
  }, [activeHostMeta?.autoRenew]);

  useEffect(() => {
    if (!open || !activeHost) return;
    clearHostViewState();
    setAutoRenew(typeof activeHostMeta?.autoRenew === 'boolean' ? activeHostMeta.autoRenew : false);
    void loadHostData(activeHost);
  }, [open, activeHost, loadHostData, clearHostViewState, activeHostMeta?.autoRenew]);

  useEffect(() => {
    if (!open || !activeHost) return;
    const timer = window.setInterval(() => {
      if (inProgressRef.current) void loadHostData(activeHost, true);
    }, 5000);
    return () => window.clearInterval(timer);
  }, [open, activeHost, loadHostData]);

  const handleToggleAutoRenew = async (next: boolean) => {
    if (!activeHost || !isBound || togglingAuto) return;
    const targetHost = activeHost;
    setTogglingAuto(true);
    try {
      const matchedDomain =
        domainRecord && normalizeHost(domainRecord.name ?? '') === targetHost ? domainRecord : null;
      const response = await webDomainUpsert(
        {
          ...(matchedDomain?.id ? { id: matchedDomain.id } : {}),
          name: targetHost,
          autoRequestCertificate: next,
          isVerified: matchedDomain?.isVerified ?? false,
          freeCertMessage: next ? '' : (matchedDomain?.freeCertMessage ?? ''),
        },
        { ignoreGlobalError: true },
      );
      if (response.code === 200) {
        if (activeHostRef.current === targetHost) setAutoRenew(next);
        notifySuccess('自动续期设置已更新', next ? `${targetHost} 已开启 ACME 自动续期` : `${targetHost} 已关闭 ACME 自动续期`);
        if (activeHostRef.current === targetHost) await loadHostData(targetHost, true);
        onChanged?.();
      } else {
        notifyError('更新失败', response.errMsg || '无法更新自动续期配置');
      }
    } catch (reason) {
      notifyError('更新失败', extractErrorMessage(reason, '无法更新自动续期配置'));
    } finally {
      setTogglingAuto(false);
    }
  };

  const handleRequestCertificate = async (force = false, expectedHost = activeHost) => {
    const targetHost = expectedHost;
    if (!targetHost || !openRef.current || activeHostRef.current !== targetHost || !isBoundRef.current || requestingRef.current) return;
    requestingRef.current = true;
    setRequesting(true);
    try {
      const response = await webDomainRequestCertificate({ name: targetHost, ...(force ? { force: true } : {}) }, { ignoreGlobalError: true });
      if (response.code === 200 && response.data) {
        const result = certificateRequestOutcome(response.data);
        if (result.type === 'success') notifySuccess(force ? '强制续期' : '证书申请', result.message);
        else if (result.type === 'error') notifyError(force ? '强制续期' : '证书申请', result.message);
        else toast({ title: force ? '强制续期' : '证书申请', description: result.message, duration: 5000 });
        onChanged?.();
      } else {
        notifyError(force ? '强制续期失败' : '证书申请失败', response.errMsg || '请求未能完成，请稍后重试。');
      }
    } catch (reason) {
      notifyError(force ? '强制续期失败' : '证书申请失败', extractErrorMessage(reason, '请求未能完成，请稍后重试。'));
    } finally {
      if (activeHostRef.current === targetHost) await loadHostData(targetHost, true);
      requestingRef.current = false;
      setRequesting(false);
    }
  };

  const handlePreflight = async () => {
    const targetHost = activeHost;
    if (!targetHost || preflighting) return;
    setPreflighting(true);
    setPreflightError('');
    try {
      const response = await webDomainPreflightCertificate({ name: targetHost }, { ignoreGlobalError: true });
      if (activeHostRef.current !== targetHost) return;
      if (response.code === 200 && response.data) {
        setPreflightReport(response.data);
      } else {
        setPreflightReport(null);
        setPreflightError(response.errMsg || '预检未能完成，请稍后重试。');
      }
    } catch (reason) {
      if (activeHostRef.current !== targetHost) return;
      setPreflightReport(null);
      setPreflightError(extractErrorMessage(reason, '预检未能完成，请稍后重试。'));
    } finally {
      setPreflighting(false);
    }
  };

  const confirmForceRenew = () => {
    if (!activeHost || !isBound || !autoRenew || loading || mutationInFlight || forceConfirmOpenRef.current) return;
    const targetHost = activeHost;
    forceConfirmOpenRef.current = true;
    void Promise.resolve(
      confirmDanger({
        title: `强制续期 ${targetHost} 的证书？`,
        description: '将跳过续期窗口限制并立即向 ACME CA 申请新证书；频繁强制申请可能触发 Let’s Encrypt 频控（同一域名每周最多 5 次重复证书）。',
        confirmText: '确认强制续期',
        cancelText: '取消',
        onConfirm: () => handleRequestCertificate(true, targetHost),
      }),
    ).finally(() => {
      forceConfirmOpenRef.current = false;
    });
  };

  const handleOrderAction = async (order: ACMEOrder, action: 'cancel' | 'retry') => {
    if (!isBound || busyOrderId) return;
    const targetHost = activeHost;
    setBusyOrderId(order.id);
    try {
      const response = action === 'cancel' ? await cancelACMEOrder(order.id) : await retryACMEOrder(order.id);
      if (response.code === 200) {
        notifySuccess(action === 'cancel' ? '订单已取消' : '已触发重试', `订单 #${order.id}`);
        if (activeHostRef.current === targetHost) await loadHostData(targetHost, true);
        onChanged?.();
      } else {
        notifyError('操作失败', response.errMsg || '请稍后重试');
      }
    } catch (reason) {
      notifyError('操作失败', extractErrorMessage(reason, '请稍后重试'));
    } finally {
      setBusyOrderId(null);
    }
  };

  const toggleOrderLogs = async (orderId: string) => {
    if (expandedOrderId === orderId) {
      setExpandedOrderId(null);
      return;
    }
    setExpandedOrderId(orderId);
    setLoadingLogsFor(orderId);
    setOrderLogErrors((prev) => ({ ...prev, [orderId]: '' }));
    try {
      const response = await getACMEOrderLogs(orderId, { pageIndex: 1, pageSize: 20 }, { ignoreGlobalError: true });
      if (response.code === 200 && response.data) {
        setOrderLogs((prev) => ({ ...prev, [orderId]: response.data!.records ?? [] }));
      } else {
        setOrderLogErrors((prev) => ({ ...prev, [orderId]: response.errMsg || '无法加载步骤日志' }));
      }
    } catch (reason) {
      setOrderLogErrors((prev) => ({ ...prev, [orderId]: extractErrorMessage(reason, '无法加载步骤日志') }));
    } finally {
      setLoadingLogsFor(null);
    }
  };

  const cert = status?.certificate;
  const latestOrder = status?.acmeOrder;

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent className="max-h-[85vh] max-w-3xl overflow-y-auto">
        <DialogHeader>
          <DialogTitle>{title || (activeHost ? `证书管理 · ${activeHost}` : '证书管理')}</DialogTitle>
          <DialogDescription>
            查看当前 TLS 证书详情、切换 ACME 自动续期、立即申请/续期证书，以及处理最近 ACME 订单。
          </DialogDescription>
        </DialogHeader>

        {uniqueHosts.length === 0 ? (
          <MonAlert type="warning" message="该站点尚未配置可用 Host，请先在站点配置中添加主机后再管理证书。" />
        ) : (
          <div className="flex flex-col gap-4">
            {uniqueHosts.length > 1 ? (
              <div className="flex flex-wrap items-center gap-2 border-b pb-3" role="group" aria-label="选择主机">
                {uniqueHosts.map((item) => {
                  const selected = item.hostname === activeHost;
                  return (
                    <Button
                      key={item.hostname}
                      type="button"
                      size="sm"
                      variant={selected ? 'default' : 'outline'}
                      aria-pressed={selected}
                      disabled={mutationInFlight}
                      onClick={() => setSelectedHost(item.hostname)}
                    >
                      <span>{item.hostname}</span>
                      {item.role === 'primary' ? (
                        <Badge variant={selected ? 'secondary' : 'info'} className="ml-1.5">主站</Badge>
                      ) : null}
                    </Button>
                  );
                })}
              </div>
            ) : null}

            {error ? <MonAlert type="error" message={error} /> : null}
            {!isBound ? (
              <MonAlert type="info" message="该 Host 尚未关联站点，当前仅支持查看证书与历史订单；如需开启自动续期或申请新证书，请先在站点配置中绑定该 Host。" />
            ) : null}

            <Card>
              <CardHeader className="py-3">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex flex-wrap items-center gap-2">
                    <CardTitle className="text-sm font-medium">{activeHost}</CardTitle>
                    {renderCertificateBadge(status, loading)}
                    {latestOrder?.exists ? (
                      <Badge variant={ORDER_STATUS_META[latestOrder.status ?? '']?.variant ?? 'secondary'}>
                        ACME：{ORDER_STATUS_META[latestOrder.status ?? '']?.text ?? latestOrder.status}
                      </Badge>
                    ) : (
                      <Badge variant="secondary">暂无 ACME 订单</Badge>
                    )}
                  </div>
                  <Button type="button" size="sm" variant="outline" loading={loading} onClick={() => void loadHostData(activeHost)}>
                    刷新状态
                  </Button>
                </div>
              </CardHeader>
              <CardContent className="space-y-3 pt-0">
                <div className="flex flex-wrap items-center justify-between gap-3 rounded-md border bg-muted/30 px-3 py-2.5">
                  <div className="flex items-center gap-2.5">
                    <Switch
                      id={autoRenewSwitchId}
                      checked={autoRenew}
                      disabled={!isBound || loading || mutationInFlight}
                      onCheckedChange={(checked) => void handleToggleAutoRenew(checked)}
                    />
                    <label htmlFor={autoRenewSwitchId} className="flex cursor-pointer flex-col">
                      <span className="text-sm font-medium">ACME 证书自动续期</span>
                      <span className="text-xs text-muted-foreground">
                        {autoRenew ? '已开启：到期前自动续期，并允许立即申请/续期' : '已关闭：不会自动续期，开启后可立即申请'}
                      </span>
                    </label>
                  </div>
                  <div className="flex flex-wrap items-center gap-2">
                    <Button
                      type="button"
                      size="sm"
                      variant="outline"
                      disabled={!activeHost || preflighting}
                      loading={preflighting}
                      onClick={() => void handlePreflight()}
                    >
                      连通性预检
                    </Button>
                    <Button
                      type="button"
                      size="sm"
                      disabled={!isBound || !autoRenew || loading || mutationInFlight}
                      loading={requesting}
                      onClick={() => void handleRequestCertificate(false)}
                    >
                      {cert?.exists ? '立即续期 / 申请' : '立即申请证书'}
                    </Button>
                    {cert?.exists && cert.validity === 'valid' ? (
                      <Button
                        type="button"
                        size="sm"
                        variant="outline"
                        disabled={!isBound || !autoRenew || loading || mutationInFlight}
                        onClick={confirmForceRenew}
                      >
                        强制续期
                      </Button>
                    ) : null}
                  </div>
                </div>

                {preflightError ? <MonAlert type="error" message={`预检失败：${preflightError}`} /> : null}
                {preflightReport ? (
                  <div className="space-y-2 rounded-md border bg-muted/20 p-3">
                    <div className="flex flex-wrap items-center justify-between gap-2">
                      <div className="flex flex-wrap items-center gap-2">
                        <Badge variant={preflightReport.ready ? 'success' : 'destructive'}>
                          {preflightReport.ready ? '预检通过' : '预检未通过'}
                        </Badge>
                        <span className="text-sm font-medium">{preflightReport.summary}</span>
                      </div>
                      <span className="text-xs text-muted-foreground">
                        不消耗 CA 配额 · {formatDateTime(preflightReport.checkedAt)}
                      </span>
                    </div>
                    <div className="flex flex-col gap-1.5">
                      {preflightReport.checks.map((check) => (
                        <div key={check.name} className="rounded border bg-background/70 px-2.5 py-2 text-xs">
                          <div className="flex flex-wrap items-center gap-2">
                            <Badge variant={check.status === 'pass' ? 'success' : check.status === 'warn' ? 'warning' : 'destructive'}>
                              {check.status === 'pass' ? '通过' : check.status === 'warn' ? '警告' : '失败'}
                            </Badge>
                            <span className="font-medium">{PREFLIGHT_CHECK_LABELS[check.name] ?? check.name}</span>
                            <span className="text-muted-foreground">{check.message}</span>
                          </div>
                          {check.details && check.details.length > 0 ? (
                            <ul className="mt-1.5 list-disc space-y-0.5 pl-5 font-mono text-[11px] text-muted-foreground">
                              {check.details.map((detail, idx) => <li key={idx} className="break-all">{detail}</li>)}
                            </ul>
                          ) : null}
                        </div>
                      ))}
                    </div>
                    {preflightReport.errorClass === 'invalid_email' ? (
                      <div className="pt-1 text-xs">
                        <Link className="font-medium text-primary hover:underline" to="/systems/runtime?group=acme" onClick={() => onOpenChange(false)}>
                          前往修正全局 ACME 邮箱 →
                        </Link>
                      </div>
                    ) : null}
                  </div>
                ) : null}

                {domainRecord?.freeCertMessage ? (
                  <MonAlert type="warning" message={`上次申请提示：${domainRecord.freeCertMessage}`} />
                ) : null}

                {status ? (
                  <p className="text-xs text-muted-foreground">
                    状态更新时间：{formatDateTime(status.checkedAt)}
                    {latestOrder?.isInProgress && latestOrder.nextAttemptAt ? (
                      <> · 下次重试：{formatDateTime(latestOrder.nextAttemptAt)}</>
                    ) : null}
                    {latestOrder?.errorMessage ? ` · ${latestOrder.errorMessage}` : ''}
                  </p>
                ) : null}
              </CardContent>
            </Card>

            <Card>
              <CardHeader className="py-3">
                <CardTitle className="text-sm font-medium">当前证书详情</CardTitle>
              </CardHeader>
              <CardContent className="pt-0">
                {cert?.exists ? (
                  <Descriptions
                    bordered
                    column={2}
                    items={[
                      { key: 'san', label: 'Host / SAN', span: 2, children: (cert.dnsNames ?? []).join(', ') || '—' },
                      {
                        key: 'period',
                        label: '有效期',
                        span: 2,
                        children: (
                          <span>
                            {formatDateTime(cert.notBefore)} → {formatDateTime(cert.notAfter)}
                            <span className="ml-2 text-muted-foreground">（剩余 {cert.remainingDays} 天）</span>
                          </span>
                        ),
                      },
                      { key: 'issuer', label: '签发者', children: cert.issuer || '—' },
                      { key: 'source', label: '来源', children: cert.source || '—' },
                      { key: 'serial', label: '序列号', children: <span className="font-mono text-xs">{cert.serialNumber || '—'}</span> },
                      { key: 'active', label: '活动证书', children: cert.isActive ? '是' : '否' },
                      {
                        key: 'fingerprint',
                        label: 'SHA-256 指纹',
                        span: 2,
                        children: <span className="break-all font-mono text-xs">{cert.fingerprint || '—'}</span>,
                      },
                    ]}
                  />
                ) : (
                  <p className="py-2 text-sm text-muted-foreground">
                    {loading ? '正在加载证书详情…' : '当前未检测到有效证书。请开启 ACME 自动续期并点击「立即申请证书」。'}
                  </p>
                )}
              </CardContent>
            </Card>

            <Card>
              <CardHeader className="py-3">
                <div className="flex items-center justify-between gap-2">
                  <CardTitle className="text-sm font-medium">最近 ACME 订单</CardTitle>
                  <Link className="text-xs text-primary hover:underline" to={acmeOrdersPath(activeHost)} target="_blank" rel="noreferrer">
                    查看完整订单页
                  </Link>
                </div>
              </CardHeader>
              <CardContent className="pt-0">
                {orders.length === 0 ? (
                  <p className="py-2 text-sm text-muted-foreground">暂无该域名的近期 ACME 订单记录。</p>
                ) : (
                  <div className="flex flex-col divide-y rounded-md border">
                    {orders.map((order) => {
                      const meta = ORDER_STATUS_META[order.status] ?? { variant: 'secondary' as const, text: order.status };
                      const expanded = expandedOrderId === order.id;
                      const logs = orderLogs[order.id] ?? [];
                      const logError = orderLogErrors[order.id];
                      return (
                        <div key={order.id} className="flex flex-col gap-2 p-3">
                          <div className="flex flex-wrap items-center justify-between gap-2">
                            <div className="flex flex-wrap items-center gap-2 text-sm">
                              <span className="font-mono text-xs text-muted-foreground">#{order.id}</span>
                              <Badge variant={meta.variant}>{meta.text}</Badge>
                              <span className="text-xs text-muted-foreground">第 {order.attempt} 次尝试</span>
                              <span className="text-xs text-muted-foreground">
                                更新于 {formatDateTime(order.updatedAt)}
                              </span>
                            </div>
                            <div className="flex flex-wrap items-center gap-1.5">
                              <Button
                                type="button"
                                size="sm"
                                variant="outline"
                                aria-expanded={expanded}
                                onClick={() => void toggleOrderLogs(order.id)}
                              >
                                {expanded ? '收起日志' : '步骤日志'}
                              </Button>
                              {CANCELABLE_STATUSES.has(order.status) ? (
                                <Button
                                  type="button"
                                  size="sm"
                                  variant="outline"
                                  disabled={!isBound || Boolean(busyOrderId)}
                                  loading={busyOrderId === order.id}
                                  onClick={() => void handleOrderAction(order, 'cancel')}
                                >
                                  取消
                                </Button>
                              ) : null}
                              {RETRYABLE_STATUSES.has(order.status) ? (
                                <Button
                                  type="button"
                                  size="sm"
                                  variant="outline"
                                  disabled={!isBound || Boolean(busyOrderId)}
                                  loading={busyOrderId === order.id}
                                  onClick={() => void handleOrderAction(order, 'retry')}
                                >
                                  重试
                                </Button>
                              ) : null}
                            </div>
                          </div>
                          {order.errorMessage ? (
                            <p className="break-all text-xs text-destructive">{order.errorMessage}</p>
                          ) : null}
                          {expanded ? (
                            <div className="rounded bg-muted/40 p-2.5 text-xs">
                              {loadingLogsFor === order.id ? (
                                <span className="text-muted-foreground">加载日志中…</span>
                              ) : logError ? (
                                <span className="text-destructive">{logError}</span>
                              ) : logs.length === 0 ? (
                                <span className="text-muted-foreground">暂无步骤日志</span>
                              ) : (
                                <div className="flex flex-col gap-1.5">
                                  {logs.map((log) => (
                                    <div key={log.id} className="flex flex-wrap items-baseline gap-2 border-b border-border/50 pb-1 last:border-b-0 last:pb-0">
                                      <span className="text-muted-foreground">{formatDateTime(log.occurredAt)}</span>
                                      <span className="font-mono">{log.operation}</span>
                                      <Badge variant={log.result === 'failure' ? 'destructive' : log.result === 'success' ? 'success' : 'secondary'}>
                                        {log.status}
                                      </Badge>
                                      {log.message ? <span className="break-all text-foreground">{log.message}</span> : null}
                                    </div>
                                  ))}
                                </div>
                              )}
                            </div>
                          ) : null}
                        </div>
                      );
                    })}
                  </div>
                )}
              </CardContent>
            </Card>
          </div>
        )}
      </DialogContent>
    </Dialog>
  );
};
