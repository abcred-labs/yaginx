import type { SystemCapabilities } from "@/api/capabilities";

export interface IMenuLink {
  path: string;
  title: string;
  icon?: string;
  children?: IMenuLink[];
}

export const menus: IMenuLink[] = [
  {
    path: "/",
    title: "概览",
    icon: "HomeOutlined",
  },
  {
    path: "/website",
    title: "流量与配置",
    icon: "ClusterOutlined",
    children: [
      { path: "/website", title: "站点管理", icon: "GlobalOutlined" },
      { path: "/resource/hosts", title: "Host 目录", icon: "GlobalOutlined" },
      { path: "/access-control/ip-blacklist", title: "访问控制", icon: "StopOutlined" }
    ]
  },
  {
    path: "/monitor/traffic/request-trend",
    title: "可观测性",
    icon: "RadarChartOutlined",
    children: [
      {
        path: "/monitor/traffic/request-trend",
        title: "流量分析",
        icon: "LineChartOutlined",
      },
      {
        path: "/monitor/requestHistory/list",
        title: "请求追踪",
        icon: "ProfileOutlined",
      },
    ],
  },
  {
    path: "/systems/oidc",
    title: "安全与集成",
    icon: "SafetyCertificateOutlined",
    children: [
      {
        path: "/systems/oidc",
        title: "单点登录",
        icon: "SafetyCertificateOutlined",
      },
      {
        path: "/systems/integrations",
        title: "API 与 MCP",
        icon: "ApiOutlined",
      },
      {
        path: "/systems/account",
        title: "账号与安全",
        icon: "UserOutlined",
      },
    ],
  },
  {
    path: "/systems/runtime",
    title: "系统与运维",
    icon: "SettingOutlined",
    children: [
      {
        path: "/systems/runtime",
        title: "运行配置",
        icon: "SettingOutlined",
      },
      {
        path: "/systems/acme",
        title: "ACME 订单",
        icon: "SafetyCertificateOutlined",
      },
      {
        path: "/systems/nodes",
        title: "节点与发布",
        icon: "ClusterOutlined",
      },
      {
        path: "/systems/notifications",
        title: "通知设置",
        icon: "MailOutlined",
      },
      {
        path: "/systems/database",
        title: "数据库诊断",
        icon: "DatabaseOutlined",
      }
    ],
  },
];

export function filterMenusByCapabilities(items: IMenuLink[], capabilities: SystemCapabilities): IMenuLink[] {
  const { features, storageDriver } = capabilities;
  const isPathAllowed = (path: string): boolean => {
    if (path === "/monitor/traffic/request-trend") return features.analytics;
    if (path === "/monitor/requestHistory/list") return features.requestHistory;
    if (path === "/systems/nodes") return features.multiNode;
    return true;
  };
  const labelFor = (item: IMenuLink): string => {
    if (item.path === "/systems/database" && storageDriver === "sqlite") {
      return "存储与升级";
    }
    return item.title;
  };
  return items
    .map((section) => {
      if (section.children?.length) {
        const nextChildren = section.children
          .filter((child) => isPathAllowed(child.path))
          .map((child) => ({ ...child, title: labelFor(child) }));
        if (nextChildren.length === 0) return null;
        return { ...section, children: nextChildren };
      }
      return isPathAllowed(section.path) ? { ...section, title: labelFor(section) } : null;
    })
    .filter((section): section is IMenuLink => section !== null);
}
