import React, { useEffect, useState } from "react";
import { Badge, Button, Card, Spin } from "@modra/react";
import { useNavigate } from "react-router-dom";
import { getResourceCatalog } from "@/api/analytics";
import { websiteSearch } from "@/api/website";
import { getACMEOrders } from "@/api/acme";
import { WorkbenchPage, SectionCard } from "@/ui/workbench";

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

  const load = async () => {
    setLoading(true);
    try {
      const [sitesRes, catalogRes, ordersRes] = await Promise.all([
        websiteSearch({ pageIndex: 1, pageSize: 1 }),
        getResourceCatalog({ pageIndex: 1, pageSize: 200 }),
        getACMEOrders({ pageIndex: 1, pageSize: 50 }),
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
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    void load();
  }, []);

  return (
    <WorkbenchPage
      eyebrow="OVERVIEW / LITE MODE"
      title="网关概览（SQLite 轻量模式）"
      description="单机嵌入式控制面：零外部数据库依赖，完整保留代理路由、ACME 证书、IP 黑名单与热重载能力。"
      extra={(
        <div className="flex items-center gap-2">
          <Badge variant="warning">SQLite Lite Mode</Badge>
          <Button variant="outline" onClick={() => void load()} disabled={loading}>刷新</Button>
          <Button variant="default" onClick={() => navigate("/website/create")}>新建站点</Button>
        </div>
      )}
    >
      {loading ? (
        <div className="flex justify-center py-12"><Spin /></div>
      ) : (
        <div className="space-y-4">
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2 lg:grid-cols-4">
            <Card className="p-4">
              <div className="text-xs text-muted-foreground">托管站点</div>
              <div className="mt-1 text-2xl font-semibold">{summary.websites}</div>
              <Button variant="link" className="mt-2 h-auto p-0 text-xs" onClick={() => navigate("/website")}>管理站点 →</Button>
            </Card>
            <Card className="p-4">
              <div className="text-xs text-muted-foreground">Host 目录</div>
              <div className="mt-1 text-2xl font-semibold">{summary.hosts}</div>
              <Button variant="link" className="mt-2 h-auto p-0 text-xs" onClick={() => navigate("/resource/hosts")}>查看 Host 与证书 →</Button>
            </Card>
            <Card className="p-4">
              <div className="text-xs text-muted-foreground">有效 HTTPS 证书</div>
              <div className="mt-1 flex items-baseline gap-2">
                <span className="text-2xl font-semibold">{summary.activeCerts}</span>
                {summary.expiringCerts > 0 ? (
                  <Badge variant="warning">{summary.expiringCerts} 个即将过期</Badge>
                ) : null}
              </div>
              <Button variant="link" className="mt-2 h-auto p-0 text-xs" onClick={() => navigate("/systems/acme")}>ACME 订单 →</Button>
            </Card>
            <Card className="p-4">
              <div className="text-xs text-muted-foreground">进行中 ACME 订单</div>
              <div className="mt-1 text-2xl font-semibold">{summary.activeOrders}</div>
              <Button variant="link" className="mt-2 h-auto p-0 text-xs" onClick={() => navigate("/access-control/ip-blacklist")}>访问控制 →</Button>
            </Card>
          </div>

          <SectionCard
            title="可观测性与存储说明"
            description="Lite 模式关闭了高频请求历史与流量报表入库，以消除 SQLite 写锁竞争。"
          >
            <div className="space-y-2 text-sm text-muted-foreground">
              <div>• 实时流量、延迟与状态码指标请通过管理端口 <code className="font-mono text-foreground">/metrics</code>（Prometheus）采集。</div>
              <div>• 访问与系统日志已输出至标准输出 / systemd journald。</div>
              <div className="pt-2">
                <Button variant="outline" size="sm" onClick={() => navigate("/systems/database")}>
                  查看 SQLite 备份与无损升级到 PostgreSQL 指引
                </Button>
              </div>
            </div>
          </SectionCard>
        </div>
      )}
    </WorkbenchPage>
  );
};
