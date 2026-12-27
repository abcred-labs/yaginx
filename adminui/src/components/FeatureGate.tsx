import React from "react";
import { Button, Card, CardContent, Result, StatusBadge } from "@modra/react";
import { useNavigate } from "react-router-dom";
import type { SystemFeatures } from "@/api/capabilities";
import { useCapabilities } from "@/hooks/useCapabilities";
import { usePublishPageMeta } from "@/layouts/PageMeta";
import { CommandSnippet } from "@/components/CommandSnippet";
import Loading from "@/components/Loading";

interface FeatureGateProps {
  feature: keyof SystemFeatures;
  title: string;
  description?: string;
  children: React.ReactNode;
}

const MIGRATE_COMMANDS = [
  "sudo systemctl stop yaginx",
  'sudo yaginx database migrate-to-postgres --config /etc/yaginx/config.json --target-dsn "postgres://..." --switch-config',
  "sudo systemctl start yaginx",
];

export const PostgresRequiredNotice: React.FC<{
  title: string;
  description?: string;
}> = ({ title, description }) => {
  const navigate = useNavigate();
  usePublishPageMeta({
    trail: "SQLITE LITE MODE",
    title,
    description: description ?? "该功能仅在 PostgreSQL 完整模式下可用。",
  });
  return (
    <div className="mx-auto max-w-3xl py-6">
      <Card>
        <CardContent className="space-y-4 p-6">
          <div className="flex justify-center">
            <StatusBadge tone="warning" dot>SQLite 轻量模式</StatusBadge>
          </div>
          <Result
            status="info"
            title={title}
            subTitle={
              description ??
              "当前网关运行在 SQLite 轻量模式（Lite Mode），已裁剪高频遥测入库、流量物化报表、多节点协调与 PostgreSQL 引擎诊断，以保证单机零外部数据库依赖与极低资源占用。"
            }
            extra={(
              <div className="flex flex-wrap items-center justify-center gap-2">
                <Button variant="outline" onClick={() => navigate("/")}>
                  返回概览
                </Button>
                <Button onClick={() => navigate("/systems/database")}>
                  查看存储与升级指引
                </Button>
              </div>
            )}
          />
          <div className="space-y-2 rounded-md border border-border bg-muted/40 p-4">
            <div className="text-xs font-medium text-muted-foreground">
              随时可通过一条命令无损升级到 PostgreSQL 完整模式（保留全部站点、证书、ACME 账户、黑名单与账号会话）：
            </div>
            <div className="flex flex-col gap-2">
              {MIGRATE_COMMANDS.map((cmd) => (
                <CommandSnippet key={cmd} value={cmd} />
              ))}
            </div>
          </div>
        </CardContent>
      </Card>
    </div>
  );
};

export const FeatureGate: React.FC<FeatureGateProps> = ({ feature, title, description, children }) => {
  const { hasFeature, loaded } = useCapabilities();
  if (!loaded) {
    return <Loading />;
  }
  if (!hasFeature(feature)) {
    return <PostgresRequiredNotice title={title} description={description} />;
  }
  return <>{children}</>;
};
