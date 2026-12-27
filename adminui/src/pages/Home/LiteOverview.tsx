import React, { useEffect, useState } from "react";
import { Badge, Button, Card, CardContent, Spin, StatusBadge } from "@modra/react";
import { useNavigate } from "react-router-dom";
import {
  getGatewayDiagnosticsOverview,
  getResourceCatalog,
  type IGatewayDiagnosticsOverview,
} from "@/api/analytics";
import { websiteSearch } from "@/api/website";
import { getACMEOrders } from "@/api/acme";
import { CommandSnippet } from "@/components/CommandSnippet";
import { formatNumber } from "@/utils/formatters";
import { WorkbenchPage, SectionCard } from "@/ui/workbench";

function formatCompactBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let value = bytes;
  let idx = 0;
  while (value >= 1024 && idx < units.length - 1) {
    value /= 1024;
    idx += 1;
  }
  return idx === 0 ? `${Math.round(value)} B` : `${value.toFixed(1)} ${units[idx]}`;
}

interface LiteSummary {
  websites: number;
  hosts: number;
  activeCerts: number;
  expiringCerts: number;
  activeOrders: number;
}

export const LiteOverview: React.FC = () => {
  const navigate = useNavigate();
  const [loading, setLoading] = useState(true);
  const [summary, setSummary] = useState<LiteSummary>({
    websites: 0,
    hosts: 0,
    activeCerts: 0,
    expiringCerts: 0,
    activeOrders: 0,
  });
  const [diagnostics, setDiagnostics] = useState<IGatewayDiagnosticsOverview | null>(null);

  const load = async () => {
    setLoading(true);
    try {
      const [sitesRes, catalogRes, ordersRes, diagRes] = await Promise.all([
        websiteSearch({ pageIndex: 1, pageSize: 1 }),
        getResourceCatalog({ pageIndex: 1, pageSize: 200 }),
        getACMEOrders({ pageIndex: 1, pageSize: 50 }),
        getGatewayDiagnosticsOverview({ ignoreGlobalError: true }).catch(() => null),
      ]);
      const nowSec = Math.floor(Date.now() / 1000);
      const warnCutoff = nowSec + 15 * 24 * 3600;
      const hosts = catalogRes.data?.records ?? [];
      let activeCerts = 0;
      let expiringCerts = 0;
      for (const h of hosts) {
        if (h.certificate?.isActive && h.certificate.notAfter > nowSec) {
          activeCerts++;
          if (h.certificate.notAfter <= warnCutoff) {
            expiringCerts++;
          }
        }
      }
      const orders = ordersRes.data?.records ?? [];
      const activeOrders = orders.filter((o) =>
        ["pending", "locked", "authorizing", "finalizing", "retry_wait"].includes(o.status),
      ).length;
      setSummary({
        websites: Number(sitesRes.data?.paging?.total ?? 0),
        hosts: Number(catalogRes.data?.paging?.total ?? hosts.length),
        activeCerts,
        expiringCerts,
        activeOrders,
      });
      if (diagRes?.code === 200 && diagRes.data) {
        setDiagnostics(diagRes.data);
      }
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    void load();
  }, []);

  const runtime = diagnostics?.runtime;
  const healthLevel = diagnostics?.health?.level ?? "healthy";
  const healthTone = healthLevel === "critical" ? "error" : healthLevel === "warning" ? "warning" : "success";
  const healthLabel = healthLevel === "critical" ? "异常" : healthLevel === "warning" ? "注意" : "健康";

  return (
    <WorkbenchPage
      eyebrow="OVERVIEW / LITE MODE"
      title="网关概览（SQLite 轻量模式）"
      description="单机嵌入式控制面：零外部数据库依赖，完整保留代理路由、ACME 证书、OIDC SSO、IP 黑名单与热重载能力。"
      extra={(
        <div className="flex items-center gap-2">
          <Button variant="outline" onClick={() => void load()} disabled={loading}>刷新</Button>
          <Button variant="default" onClick={() => navigate("/website/create")}>新建站点</Button>
        </div>
      )}
    >
      {loading && !diagnostics && summary.websites === 0 ? (
        <div className="flex justify-center py-12"><Spin /></div>
      ) : (
        <div className="space-y-4">
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4">
            <Card>
              <CardContent className="p-4">
                <div className="text-xs text-muted-foreground">托管站点</div>
                <div className="mt-1 text-2xl font-semibold tabular-nums">{formatNumber(summary.websites)}</div>
                <Button variant="link" className="mt-2 h-auto p-0 text-xs" onClick={() => navigate("/website")}>管理站点 →</Button>
              </CardContent>
            </Card>
            <Card>
              <CardContent className="p-4">
                <div className="text-xs text-muted-foreground">Host 目录</div>
                <div className="mt-1 text-2xl font-semibold tabular-nums">{formatNumber(summary.hosts)}</div>
                <Button variant="link" className="mt-2 h-auto p-0 text-xs" onClick={() => navigate("/resource/hosts")}>查看 Host 与证书 →</Button>
              </CardContent>
            </Card>
            <Card>
              <CardContent className="p-4">
                <div className="text-xs text-muted-foreground">有效 HTTPS 证书</div>
                <div className="mt-1 flex items-baseline gap-2">
                  <span className="text-2xl font-semibold tabular-nums">{formatNumber(summary.activeCerts)}</span>
                  {summary.expiringCerts > 0 ? (
                    <Badge variant="warning">{summary.expiringCerts} 个即将过期</Badge>
                  ) : null}
                </div>
                <Button variant="link" className="mt-2 h-auto p-0 text-xs" onClick={() => navigate("/systems/acme")}>ACME 订单 →</Button>
              </CardContent>
            </Card>
            <Card>
              <CardContent className="p-4">
                <div className="text-xs text-muted-foreground">进行中 ACME 订单</div>
                <div className="mt-1 text-2xl font-semibold tabular-nums">{formatNumber(summary.activeOrders)}</div>
                <Button variant="link" className="mt-2 h-auto p-0 text-xs" onClick={() => navigate("/systems/acme")}>查看 ACME 订单 →</Button>
              </CardContent>
            </Card>
          </div>

          {runtime ? (
            <SectionCard
              title="单机运行态"
              description="实时读取当前 Yaginx 网关进程内存、协程与在途代理请求，不产生任何数据库写入。"
              extra={<StatusBadge tone={healthTone} dot>{healthLabel}</StatusBadge>}
            >
              <div className="grid grid-cols-2 gap-4 sm:grid-cols-4">
                <div>
                  <div className="text-xs text-muted-foreground">在途代理请求</div>
                  <div className="mt-1 font-mono text-lg font-semibold tabular-nums">{formatNumber(runtime.activeRequests)}</div>
                </div>
                <div>
                  <div className="text-xs text-muted-foreground">Heap 分配内存</div>
                  <div className="mt-1 font-mono text-lg font-semibold tabular-nums">{formatCompactBytes(runtime.heapAllocBytes)}</div>
                </div>
                <div>
                  <div className="text-xs text-muted-foreground">常驻内存 (RSS)</div>
                  <div className="mt-1 font-mono text-lg font-semibold tabular-nums">{formatCompactBytes(runtime.residentBytes)}</div>
                </div>
                <div>
                  <div className="text-xs text-muted-foreground">Goroutines</div>
                  <div className="mt-1 font-mono text-lg font-semibold tabular-nums">{formatNumber(runtime.goroutines)}</div>
                </div>
              </div>
            </SectionCard>
          ) : null}

          <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
            <SectionCard
              title="可观测性接入"
              description="Lite 模式关闭了高频请求历史与流量报表入库，以消除 SQLite 写锁竞争。"
            >
              <div className="space-y-3 text-sm text-muted-foreground">
                <div className="space-y-1.5">
                  <div>实时流量、延迟与状态码指标请通过管理端口采集 Prometheus 指标：</div>
                  <CommandSnippet value="/metrics" label="Prometheus 指标路径" />
                </div>
                <div className="space-y-1.5">
                  <div>访问与系统日志已输出至标准输出 / systemd journald：</div>
                  <CommandSnippet value="journalctl -u yaginx -f" label="日志查看命令" />
                </div>
              </div>
            </SectionCard>

            <SectionCard
              title="存储与无损升级"
              description="当需要多节点集群、请求追踪或长周期流量物化报表时，可随时一键迁移至 PostgreSQL。"
            >
              <div className="space-y-3 text-sm text-muted-foreground">
                <div>当前使用嵌入式 SQLite（WAL 模式），零外部依赖。迁移过程单事务原子写入，自动备份旧配置并支持 10 秒回滚。</div>
                <div className="flex flex-wrap gap-2 pt-1">
                  <Button variant="outline" size="sm" onClick={() => navigate("/systems/database")}>
                    查看备份与升级指引
                  </Button>
                  <Button variant="outline" size="sm" onClick={() => navigate("/systems/oidc")}>
                    配置 OIDC 单点登录
                  </Button>
                </div>
              </div>
            </SectionCard>
          </div>
        </div>
      )}
    </WorkbenchPage>
  );
};
