import React from "react";
import { Button, Card, Tag } from "@modra/react";
import { useNavigate } from "react-router-dom";
import type { SystemFeatures } from "@/api/capabilities";
import { useCapabilities } from "@/hooks/useCapabilities";

interface FeatureGateProps {
  feature: keyof SystemFeatures;
  title: string;
  description?: string;
  children: React.ReactNode;
}

export const PostgresRequiredNotice: React.FC<{
  title: string;
  description?: string;
}> = ({ title, description }) => {
  const navigate = useNavigate();
  return (
    <div className="mx-auto max-w-3xl py-6">
      <Card>
        <div className="space-y-4 p-6">
          <div className="flex items-center gap-2">
            <Tag color="warning">SQLite 轻量模式</Tag>
            <h2 className="text-lg font-semibold">{title}</h2>
          </div>
          <p className="text-sm text-[var(--color-text-secondary)]">
            {description ??
              "当前网关运行在 SQLite 轻量模式（Lite Mode），已裁剪高频遥测入库、流量物化报表、多节点协调与 PostgreSQL 引擎诊断，以保证单机零外部数据库依赖与极低资源占用。"}
          </p>
          <div className="rounded-md border border-[var(--color-border)] bg-[var(--color-bg-subtle)] p-4 text-xs font-mono space-y-1">
            <div className="font-sans text-xs font-medium text-[var(--color-text-secondary)] mb-2">
              随时可通过一条命令无损升级到 PostgreSQL 完整模式（保留全部站点、证书、ACME 账户、黑名单与账号会话）：
            </div>
            <div>sudo systemctl stop yaginx</div>
            <div>sudo yaginx database migrate-to-postgres --config /etc/yaginx/config.json --target-dsn &quot;postgres://...&quot; --switch-config</div>
            <div>sudo systemctl start yaginx</div>
          </div>
          <div className="flex items-center gap-2 pt-1">
            <Button variant="default" onClick={() => navigate("/")}>
              返回概览
            </Button>
            <Button onClick={() => navigate("/systems/database")}>
              查看存储与升级指引
            </Button>
          </div>
        </div>
      </Card>
    </div>
  );
};

export const FeatureGate: React.FC<FeatureGateProps> = ({ feature, title, description, children }) => {
  const { hasFeature } = useCapabilities();
  if (!hasFeature(feature)) {
    return <PostgresRequiredNotice title={title} description={description} />;
  }
  return <>{children}</>;
};
