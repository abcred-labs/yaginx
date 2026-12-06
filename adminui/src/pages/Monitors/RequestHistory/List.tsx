import { ipBlacklistLookup, ipBlacklistUpsert, websiteIPAccessUpsert } from "@/api/accessControl";
import { requestHistoryGet, requestHistorySearch, type IRequestHistoryDetail, type IRequestHistoryListItem } from "@/api/requestHistory";
import { LocalTime } from "@/components/LocalTime";
import ServerDataTable from "@/ui/ServerDataTable";
import { ClearableSelect } from "@/ui/reqFilters";
import { notifySuccess } from "@/ui/notify";
import { DataToolbar, SectionCard, WorkbenchPage } from "@/ui/workbench";
import IPProfileDrawer, { type IPBlacklistScope } from "../IPProfileDrawer";
import BlacklistScopeDialog, { type IPBlacklistTargetScope } from "../BlacklistScopeDialog";
import {
  canDecompressResponseBody,
  decompressResponseBody,
  getResponseContentEncodings
} from "./responseBodyDecoder";
import { requestHistoryDetailViewState } from "./requestHistoryDetailState";
import { RequestStatusPopover } from "./RequestStatusPopover";
import { errorCategoryLabel, statusSourceLabel } from "./requestStatusExplanation";
import {
  Badge,
  Button,
  CopyableText,
  DateTimeRangePicker,
  Descriptions,
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
  Empty,
  Input,
  InputNumber,
  JsonBlock,
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
  Spin,
  TruncatedText,
  type BadgeProps,
  type DateTimeRange,
  type DescriptionItem
} from "@modra/react";
import type { ColumnDef } from "@tanstack/react-table";
import { Check, Copy, Download, MoreHorizontal, Search } from "@/ui/icons";
import React, { useCallback, useEffect, useMemo, useState } from "react";
import { useNavigate, useSearchParams } from "react-router-dom";
import { formatBytes, formatNumber } from "@/utils/formatters";

type BadgeVariant = BadgeProps["variant"];

const exceptionStageText: Record<string, string> = {
  BeforeYarpRoute: "YARP 前",
  YarpProxyPipeline: "YARP 管线",
  YarpForwarder: "YARP 转发"
};

const proxyStageText: Record<string, string> = {
  BeforeYarpRoute: "YARP 前",
  YarpProxyPipeline: "YARP 管线",
  Completed: "完成"
};

const statusSourceText: Record<string, string> = {
  Upstream: "上游返回",
  YaginxProxy: "Yaginx 代理",
  YaginxPipeline: "Yaginx 本地",
  ClientCanceled: "客户端取消",
  CorsPreflight: "CORS 预检",
  Unknown: "未知"
};

const errorCategoryText: Record<string, string> = {
  UpstreamReturnedError: "上游原始错误",
  ClientCanceled: "客户端取消",
  UpstreamTimeout: "上游超时",
  NoAvailableDestination: "无可用上游",
  UpstreamRequestFailure: "上游请求失败",
  UpstreamResponseHeaderFailure: "上游响应头失败",
  UpstreamResponseBodyFailure: "上游响应体失败",
  UpstreamRequestBodyFailure: "上游请求体失败",
  ClientWriteFailure: "向客户端写失败",
  ProxyPipelineException: "Yaginx 管线异常",
  UnknownProxyError: "未知代理异常",
  Blacklist: "网关黑名单",
  SiteIPBlacklist: "站点黑名单",
  SiteIPWhitelist: "站点白名单",
  SiteMaintenance: "站点维护中"
};

const blacklistScopeText = (category?: string) => category === "Blacklist"
  ? "网关级（所有站点）"
  : category === "SiteIPBlacklist"
    ? "站点级"
    : category === "SiteIPWhitelist"
      ? "站点级白名单"
      : "";

const statusSourceOptions = Object.entries(statusSourceText).map(([value, label]) => ({ value, label }));
const errorCategoryOptions = Object.entries(errorCategoryText).map(([value, label]) => ({ value, label }));

const formatStage = (value?: string, labels: Record<string, string> = proxyStageText) => {
  if (!value) {
    return "-";
  }
  return labels[value] ?? value;
};

const statusVariant = (statusCode: number): BadgeVariant => {
  if (statusCode >= 600) {
    return "default";
  }
  if (statusCode >= 500 || statusCode <= 0) {
    return "destructive";
  }
  if (statusCode >= 400) {
    return "warning";
  }
  if (statusCode >= 300) {
    return "info";
  }
  return "success";
};

const sourceVariant = (statusSource?: string): BadgeVariant => {
  switch (statusSource) {
    case "Upstream":
      return "info";
    case "ClientCanceled":
      return "warning";
    case "YaginxProxy":
    case "YaginxPipeline":
      return "default";
    default:
      return "secondary";
  }
};

const decodeBody = (value?: string) => {
  if (!value) {
    return "";
  }
  try {
    const binary = atob(value);
    const bytes = Uint8Array.from(binary, (char) => char.charCodeAt(0));
    return new TextDecoder().decode(bytes);
  } catch {
    return value;
  }
};

const formatContentLengthValue = (value: string) => {
  const normalized = value.trim();
  if (!/^\d+$/.test(normalized)) {
    return value;
  }

  const bytes = Number(normalized);
  if (!Number.isSafeInteger(bytes)) {
    return value;
  }

  const readable = formatBytes(bytes);
  return bytes < 1024 ? readable : `${readable} (${formatNumber(bytes)} B)`;
};

const tryParseJsonObject = (value: string): unknown | null => {
  try {
    const parsed: unknown = JSON.parse(value);
    if (parsed === null || typeof parsed !== "object") {
      return null;
    }
    return parsed;
  } catch {
    return null;
  }
};

const parseLongJsonHeader = (value: string) => (value.length > 200 ? tryParseJsonObject(value) : null);

/** 复制按钮：写入剪贴板后短暂显示已复制。 */
const CopyButton: React.FC<{ text: string; className?: string }> = ({ text, className }) => {
  const [copied, setCopied] = useState(false);
  useEffect(() => {
    if (!copied) return;
    const timer = window.setTimeout(() => setCopied(false), 1500);
    return () => window.clearTimeout(timer);
  }, [copied]);
  return (
    <Button
      type="button"
      variant="ghost"
      size="icon"
      className={className}
      aria-label={copied ? "已复制" : "复制"}
      onClick={() => {
        void navigator.clipboard?.writeText(text).then(() => setCopied(true));
      }}
    >
      {copied ? <Check className="size-4 text-success" aria-hidden="true" /> : <Copy className="size-4" aria-hidden="true" />}
    </Button>
  );
};

const CODE_BLOCK_CLASS = "max-h-[260px] overflow-auto whitespace-pre-wrap break-words rounded-md border border-border bg-muted p-3 pe-10 font-mono text-xs";

/** 大段文本块：右上角带复制按钮。 */
const CodeBlock: React.FC<{ text: string; tone?: "default" | "danger"; className?: string }> = ({ text, tone = "default", className }) => (
  <div className={`relative ${className ?? ""}`}>
    <pre className={`${CODE_BLOCK_CLASS} ${tone === "danger" ? "border-destructive/40 bg-destructive/10" : ""}`}>{text}</pre>
    <CopyButton text={text} className="absolute end-1 top-1 size-7" />
  </div>
);

const RequestHeaderValue: React.FC<{ name: string; values?: string[] }> = ({ name, values }) => {
  const [expanded, setExpanded] = useState(false);
  const rawValue = (values ?? []).join(", ");
  useEffect(() => setExpanded(false), [rawValue]);

  if (name.toLowerCase() === "content-length") {
    return <CopyableText value={rawValue}>{(values ?? []).map(formatContentLengthValue).join(", ")}</CopyableText>;
  }

  const parsedJson = parseLongJsonHeader(rawValue);
  if (parsedJson === null) {
    return <CopyableText value={rawValue}>{rawValue}</CopyableText>;
  }

  const preview = `${rawValue.slice(0, 120)}${rawValue.length > 120 ? "…" : ""}`;
  return (
    <div className="min-w-0">
      {expanded ? (
        <JsonBlock value={parsedJson} aria-label={`${name} JSON`} />
      ) : (
        <div className="flex items-start gap-1">
          <span className="block max-h-[3.2em] min-w-0 flex-1 overflow-hidden whitespace-pre-wrap [overflow-wrap:anywhere]">{preview}</span>
          <CopyButton text={rawValue} className="size-6 shrink-0" />
        </div>
      )}
      <Button type="button" variant="link" size="sm" className="h-auto p-0" onClick={() => setExpanded((current) => !current)}>
        {expanded ? "收起" : "展开 JSON"}
      </Button>
    </div>
  );
};

const renderHeaders = (headers: Record<string, string[]> | null | undefined) => {
  const entries = Object.entries(headers ?? {});
  if (entries.length === 0) {
    return <span className="text-muted-foreground">无</span>;
  }

  return (
    <div className="grid gap-1">
      {entries.map(([key, values]) => (
        <div key={key} className="grid grid-cols-[150px_minmax(0,1fr)] items-start gap-2">
          <span className="min-w-0 font-semibold [overflow-wrap:anywhere]">{key}</span>
          <div className="min-w-0 [overflow-wrap:anywhere]">
            <RequestHeaderValue name={key} values={values} />
          </div>
        </div>
      ))}
    </div>
  );
};

const formatSource = (value?: string) => {
  if (!value) {
    return "-";
  }

  return statusSourceLabel(value);
};

const formatErrorCategory = (value?: string) => {
  if (!value) {
    return "-";
  }

  return errorCategoryLabel(value);
};

const downloadJson = (filename: string, value: unknown) => {
  const blob = new Blob([JSON.stringify(value, null, 2)], { type: "application/json;charset=utf-8" });
  const url = URL.createObjectURL(blob);
  const link = document.createElement("a");
  link.href = url;
  link.download = filename;
  document.body.appendChild(link);
  link.click();
  link.remove();
  window.setTimeout(() => URL.revokeObjectURL(url), 0);
};

const safeFilenamePart = (value: string) => value.trim().replace(/[^a-zA-Z0-9._-]+/g, "_") || "all";

const BodyBlock = ({ title, value, truncated, emptyText }: { title: string; value?: string; truncated?: boolean; emptyText: string }) => {
  if (!value) {
    return (
      <div className="mt-3">
        <span className="font-semibold">{title}</span>
        <span className="mt-1 block text-muted-foreground">{emptyText}</span>
      </div>
    );
  }

  const decoded = decodeBody(value);
  const parsedJson = tryParseJsonObject(decoded);

  return (
    <div className="mt-3">
      <div className="mb-1 flex items-center gap-2">
        <span className="font-semibold">{title}</span>
        {truncated ? <Badge variant="warning">已截断</Badge> : null}
      </div>
      {parsedJson !== null ? <JsonBlock value={parsedJson} aria-label={title} /> : <CodeBlock text={decoded} />}
    </div>
  );
};

const ResponseBodyBlock = ({
  value,
  headers,
  truncated,
  statusCode
}: {
  value?: string;
  headers: Record<string, string[]> | null | undefined;
  truncated?: boolean;
  statusCode?: number;
}) => {
  const encodings = getResponseContentEncodings(headers);
  const canDecompress = canDecompressResponseBody(encodings);
  const [view, setView] = useState<"raw" | "decoded">("raw");
  const [decodedBody, setDecodedBody] = useState("");
  const [decodeError, setDecodeError] = useState("");
  const [decoding, setDecoding] = useState(false);

  useEffect(() => {
    setView("raw");
    setDecodedBody("");
    setDecodeError("");
    setDecoding(false);
  }, [value, encodings.join(",")]);

  if (!value) {
    return (
      <div className="mt-3">
        <span className="font-semibold">Response Body</span>
        <span className="mt-1 block text-muted-foreground">
          {statusCode !== undefined && statusCode >= 200 && statusCode < 300
            ? "成功响应默认不采集 Response Body，仅保留元数据和 Header，避免保存敏感或过大的内容。"
            : "该响应未采集 Response Body。"}
        </span>
      </div>
    );
  }

  const decompress = async () => {
    setDecoding(true);
    setDecodeError("");
    const result = await decompressResponseBody(value, encodings);
    setDecoding(false);
    if (result.ok) {
      setDecodedBody(result.text);
      setView("decoded");
      return;
    }
    setDecodeError(result.error);
  };

  const displayedBody = canDecompress && view === "raw" ? value : (canDecompress ? decodedBody : decodeBody(value));
  const parsedJson = canDecompress && view === "raw" ? null : tryParseJsonObject(displayedBody);

  return (
    <div className="mt-3">
      <div className="mb-1 flex flex-wrap items-center gap-2">
        <span className="font-semibold">Response Body</span>
        {truncated ? <Badge variant="warning">已截断</Badge> : null}
        {canDecompress ? <Badge variant="info">压缩: {encodings.join(", ")}</Badge> : null}
        {canDecompress ? (
          <Button size="sm" variant="outline" loading={decoding} onClick={view === "decoded" ? () => setView("raw") : decompress}>
            {view === "decoded" ? "查看原始" : "解压查看"}
          </Button>
        ) : null}
      </div>
      {decodeError ? <span className="mb-1 block text-destructive">{decodeError}</span> : null}
      {parsedJson !== null ? <JsonBlock value={parsedJson} aria-label="Response Body" /> : <CodeBlock text={displayedBody} />}
    </div>
  );
};

const RequestIPCell = ({
  ip,
  onProfile,
  onBlacklist
}: {
  ip?: string;
  onProfile: (ip: string) => void;
  onBlacklist: (ip: string) => void;
}) => {
  const normalized = ip?.trim();
  if (!normalized) {
    return <>-</>;
  }
  return (
    <span className="group inline-flex items-center gap-0.5">
      <span>{normalized}</span>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button
            type="button"
            variant="ghost"
            size="icon"
            aria-label={`${normalized} 操作`}
            className="size-6 opacity-0 transition-opacity group-hover:opacity-100 focus-visible:opacity-100 data-[state=open]:opacity-100"
          >
            <MoreHorizontal className="size-4" aria-hidden="true" />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="start">
          <DropdownMenuItem onSelect={() => onProfile(normalized)}>IP 详情</DropdownMenuItem>
          <DropdownMenuItem className="text-destructive focus:text-destructive" onSelect={() => onBlacklist(normalized)}>选择黑名单范围</DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
    </span>
  );
};

const compactText = (value: unknown, maxWidth: number) =>
  typeof value === "string" && value ? <TruncatedText className="inline-block align-bottom" style={{ maxWidth }}>{value}</TruncatedText> : "-";

const deviceTypeLabels: Record<string, string> = { desktop: "Desktop", mobile: "Mobile", tablet: "Tablet", console: "Console", smarttv: "Smart TV", embedded: "Embedded", bot: "Bot", unknown: "Unknown" };

const clientSummaryText = (value: IRequestHistoryListItem["clientSummary"]) => {
  if (!value || value.parseStatus === "" || value.parseStatus === "unknown" || value.parseStatus === "empty") return "未解析";
  const parts = [value.browser, value.os, value.deviceType && value.deviceType !== "unknown" ? (deviceTypeLabels[value.deviceType] || value.deviceType) : ""].filter(Boolean);
  if (value.isBot) parts.unshift(value.botName || "Bot");
  return parts.length ? parts.join(" · ") : "未解析";
};

const clientParseStatusText = (value?: string) => ({ parsed: "已解析", unknown: "无法识别", empty: "无 User-Agent", disabled: "解析已关闭" }[value || ""] || "未解析");

export interface RequestHistoryListProps {
  fixedHost?: string;
  fixedWebsiteId?: string;
  embedded?: boolean;
}

const STATUS_PATTERN = /^[0-9x]{3}$/i;

export const RequestHistoryList: React.FC<RequestHistoryListProps> = ({ fixedHost, fixedWebsiteId, embedded = false }) => {
  const navigate = useNavigate();
  const [searchParams, setSearchParams] = useSearchParams();
  const initialNumber = (key: string) => { const value = Number(searchParams.get(key)); return Number.isFinite(value) && value > 0 ? value : null; };
  const [refreshTable, forceRefreshTable] = useState<number>(0);
  const [host, setHost] = useState<string>(() => searchParams.get("host") || "");
  const websiteId = fixedWebsiteId || searchParams.get("websiteId") || undefined;
  const initialStatusCodePattern = () => {
    const pattern = searchParams.get("statusCodePattern");
    if (pattern !== null) return pattern;
    const family = searchParams.get("statusFamily");
    if (family && /^[1-6]xx$/i.test(family)) return family;
    const exactStatusCode = initialNumber("statusCode");
    return exactStatusCode === null ? "" : String(exactStatusCode);
  };
  const [statusCodePattern, setStatusCodePattern] = useState<string>(initialStatusCodePattern);
  const [statusCodePatternInput, setStatusCodePatternInput] = useState<string>(initialStatusCodePattern);
  const [statusCodePatternInvalid, setStatusCodePatternInvalid] = useState(false);
  const [upstreamStatusCode, setUpstreamStatusCode] = useState<number | null>(() => initialNumber("upstreamStatusCode"));
  const [statusSource, setStatusSource] = useState<string | undefined>(undefined);
  const [errorCategory, setErrorCategory] = useState<string | undefined>(() => searchParams.get("errorCategory") || undefined);
  const [errorCode, setErrorCode] = useState<string>(() => searchParams.get("errorCode") || "");
  const [clientIp, setClientIp] = useState<string>("");
  const [userAgent, setUserAgent] = useState<string>("");
  const [clientBrowser, setClientBrowser] = useState<string>(() => searchParams.get("clientBrowser") || "");
  const [clientOs, setClientOs] = useState<string>(() => searchParams.get("clientOs") || "");
  const [clientDeviceType, setClientDeviceType] = useState<string>(() => searchParams.get("clientDeviceType") || "");
  const [clientDevice, setClientDevice] = useState<string>(() => searchParams.get("clientDevice") || "");
  const [clientBotName, setClientBotName] = useState<string>(() => searchParams.get("clientBotName") || "");
  const [clientIsBot, setClientIsBot] = useState<string>(() => searchParams.get("clientIsBot") || "");
  const [timeRange, setTimeRange] = useState<DateTimeRange | undefined>(() => {
    const from = initialNumber("from"); const to = initialNumber("to");
    return from && to ? { from: new Date(from * 1000), to: new Date(to * 1000) } : undefined;
  });
  const [detailOpen, setDetailOpen] = useState(false);
  const [detailLoading, setDetailLoading] = useState(false);
  const [detail, setDetail] = useState<IRequestHistoryDetail | null>(null);
  const [detailMissing, setDetailMissing] = useState(false);
  const [profileOpen, setProfileOpen] = useState(false);
  const [profileLoading, setProfileLoading] = useState(false);
  const [profile, setProfile] = useState<any>(null);
  const [profileError, setProfileError] = useState("");
  const [currentPageRecords, setCurrentPageRecords] = useState<IRequestHistoryListItem[]>([]);
  const [selectedRowKeys, setSelectedRowKeys] = useState<string[]>([]);
  const handlePageDataChange = useCallback((records: IRequestHistoryListItem[]) => {
    setCurrentPageRecords(records);
    setSelectedRowKeys([]);
  }, []);
  const [pendingQuickBlock, setPendingQuickBlock] = useState<string | null>(null);

  const updateStatusCodePatternInput = (value: string) => {
    setStatusCodePatternInput(value);
    if (!value.trim()) {
      setStatusCodePatternInvalid(false);
      setStatusCodePattern("");
      return;
    }
    setStatusCodePatternInvalid(!STATUS_PATTERN.test(value.trim()));
  };

  const applyStatusCodePattern = (value: string) => {
    const pattern = value.trim();
    if (!pattern) {
      setStatusCodePatternInvalid(false);
      setStatusCodePattern("");
      return;
    }
    if (!STATUS_PATTERN.test(pattern)) {
      setStatusCodePatternInvalid(true);
      return;
    }
    setStatusCodePatternInvalid(false);
    setStatusCodePattern(pattern.toLowerCase());
  };

  const externalFilterCondition = useMemo(() => {
    const filters: any = {};
    if (websiteId) filters.websiteId = websiteId;
    if (fixedHost?.trim()) {
      filters.host = fixedHost.trim();
    } else if (host.trim()) {
      filters.host = host.trim();
    }
    if (statusCodePattern) filters.statusCodePattern = statusCodePattern;
    if (upstreamStatusCode !== null) {
      filters.upstreamStatusCode = upstreamStatusCode;
    }
    if (statusSource) {
      filters.statusSource = statusSource;
    }
    if (errorCategory) {
      filters.errorCategory = errorCategory;
    }
    if (errorCode.trim()) {
      filters.errorCode = errorCode.trim();
    }
    if (clientIp.trim()) {
      filters.clientIp = clientIp.trim();
    }
    if (userAgent.trim()) {
      filters.userAgent = userAgent.trim();
    }
    if (clientBrowser.trim()) filters.clientBrowser = clientBrowser.trim();
    if (clientOs.trim()) filters.clientOs = clientOs.trim();
    if (clientDeviceType) filters.clientDeviceType = clientDeviceType;
    if (clientDevice.trim()) filters.clientDevice = clientDevice.trim();
    if (clientBotName.trim()) filters.clientBotName = clientBotName.trim();
    if (clientIsBot === "true" || clientIsBot === "false") filters.clientIsBot = clientIsBot === "true";
    if (timeRange?.from && timeRange?.to) {
      filters.from = Math.floor(timeRange.from.getTime() / 1000);
      filters.to = Math.floor(timeRange.to.getTime() / 1000);
    }
    return filters;
  }, [clientBotName, clientBrowser, clientDevice, clientDeviceType, clientIp, clientIsBot, clientOs, errorCategory, errorCode, fixedHost, host, statusCodePattern, statusSource, timeRange, upstreamStatusCode, userAgent, websiteId]);

  useEffect(() => {
    const next = new URLSearchParams(searchParams);
    const values: Record<string, string> = { clientBrowser, clientOs, clientDeviceType, clientDevice, clientBotName, clientIsBot };
    Object.entries(values).forEach(([key, value]) => value ? next.set(key, value) : next.delete(key));
    setSearchParams(next, { replace: true });
    // Only client filters are synchronized here; existing request-history URL state is preserved.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [clientBotName, clientBrowser, clientDevice, clientDeviceType, clientIsBot, clientOs]);

  const openDetail = async (record: IRequestHistoryListItem) => {
    setDetailOpen(true);
    setDetailLoading(true);
    setDetail(null);
    setDetailMissing(false);
    try {
      const response = await requestHistoryGet({ id: record.id });
      setDetail(response.data);
      setDetailMissing(response.data === null);
    } finally {
      setDetailLoading(false);
    }
  };

  const detailViewState = requestHistoryDetailViewState(detailLoading, detailMissing, Boolean(detail));

  const openIPProfile = async (ip: string) => {
    setProfileOpen(true);
    setProfileLoading(true);
    setProfile(null);
    setProfileError("");
    try {
      const response = await ipBlacklistLookup({ ip });
      setProfile(response.data);
    } catch (error) {
      const reason = error instanceof Error ? error.message : (error as { reason?: string } | null)?.reason;
      const traceId = (error as { traceId?: string } | null)?.traceId;
      setProfileError(`无法从工具服务获取该 IP 的最新资料。${reason ? `原因：${reason}` : ""}${traceId ? `（追踪号：${traceId}）` : ""}`);
    } finally {
      setProfileLoading(false);
    }
  };

  const addToBlacklist = async (cidr: string, scope: IPBlacklistScope = "ip", target: IPBlacklistTargetScope = websiteId ? "site" : "gateway") => {
    try {
      if (target === "site") {
        if (!websiteId) return;
        const response = await websiteIPAccessUpsert({ websiteId, cidr });
        const label = scope === "network" ? "网络段" : "IP";
        notifySuccess(`已添加${label}到站点黑名单`, `${response.data.cidr} 仅对当前站点生效。`);
        return;
      }
      const response = await ipBlacklistUpsert({ cidr, scope: "gateway" });
      const label = scope === "network" ? "网络段" : "IP";
      notifySuccess(`已添加${label}到网关黑名单`, `${response.data.cidr} 将在所有节点热更新。`);
    } catch {
      // FetchJson already presents the service error.
    }
  };

  const exportCurrentPage = () => {
    const hostPart = fixedHost?.trim() || host.trim();
    downloadJson(`request-history-${safeFilenamePart(hostPart)}.json`, currentPageRecords);
  };

  const exportSelected = () => {
    const selectedSet = new Set(selectedRowKeys);
    const rows = currentPageRecords.filter((item) => selectedSet.has(String(item.id)));
    if (rows.length === 0) return;
    const hostPart = fixedHost?.trim() || host.trim();
    downloadJson(`request-history-${safeFilenamePart(hostPart)}-selected.json`, rows);
    setSelectedRowKeys([]);
  };

  const columns = useMemo<ColumnDef<IRequestHistoryListItem, unknown>[]>(() => [
    {
      id: "operation",
      header: "操作",
      cell: ({ row }) => <Button size="sm" variant="outline" onClick={() => void openDetail(row.original)}>详情</Button>
    },
    {
      id: "requestAt",
      header: "时间",
      meta: { minWidth: 168 },
      cell: ({ row }) => <span className="whitespace-nowrap"><LocalTime timestamp={row.original.requestAt} /></span>
    },
    {
      id: "clientIp",
      header: "客户端IP",
      meta: { minWidth: 150 },
      cell: ({ row }) => <RequestIPCell ip={row.original.clientIp} onProfile={openIPProfile} onBlacklist={setPendingQuickBlock} />
    },
    { id: "method", header: "方法", cell: ({ row }) => row.original.method },
    {
      id: "host",
      header: "Host",
      meta: { minWidth: 176 },
      cell: ({ row }) => {
        const value = row.original.host;
        return value ? (
          <Button type="button" variant="link" className="h-auto p-0" onClick={() => navigate(`/resource/hosts/view/${encodeURIComponent(value)}`)}>
            {compactText(value, 160)}
          </Button>
        ) : "-";
      }
    },
    { id: "path", header: "Path", meta: { minWidth: 206 }, cell: ({ row }) => compactText(row.original.path, 190) },
    {
      id: "statusCode",
      header: "最终状态",
      cell: ({ row }) => <RequestStatusPopover field="final" value={row.original.statusCode} record={row.original} variant={statusVariant(row.original.statusCode)} />
    },
    {
      id: "upstreamStatusCode",
      header: "上游状态",
      cell: ({ row }) => {
        const value = row.original.upstreamStatusCode;
        return <RequestStatusPopover field="upstream" value={value} record={row.original} variant={statusVariant(value ?? 0)} />;
      }
    },
    { id: "durationMs", header: "耗时", cell: ({ row }) => `${row.original.durationMs}ms` },
    {
      id: "clientSummary",
      header: "客户端",
      meta: { minWidth: 190 },
      cell: ({ row }) => row.original.clientSummary?.isBot ? <span className="inline-flex items-center gap-1"><Badge variant="warning">Bot</Badge>{compactText(clientSummaryText(row.original.clientSummary), 140)}</span> : compactText(clientSummaryText(row.original.clientSummary), 174)
    },
    {
      id: "statusSource",
      header: "来源",
      cell: ({ row }) => row.original.statusSource ? <Badge variant={sourceVariant(row.original.statusSource)}>{formatSource(row.original.statusSource)}</Badge> : "-"
    },
    {
      id: "errorCategory",
      header: "错误分类",
      meta: { minWidth: 138 },
      cell: ({ row }) => row.original.errorCategory ? <Badge variant="warning">{formatErrorCategory(row.original.errorCategory)}</Badge> : "-"
    },
    { id: "errorCode", header: "错误代码", meta: { minWidth: 156 }, cell: ({ row }) => compactText(row.original.errorCode, 140) },
    { id: "proxyStage", header: "代理阶段", cell: ({ row }) => formatStage(row.original.proxyStage) },
    {
      id: "exceptionStage",
      header: "异常阶段",
      cell: ({ row }) => row.original.exceptionStage ? <Badge variant="destructive">{formatStage(row.original.exceptionStage, exceptionStageText)}</Badge> : "-"
    },
    { id: "forwarderError", header: "Forwarder Error", meta: { minWidth: 220 }, cell: ({ row }) => compactText(row.original.forwarderError, 204) }
    // 回调只依赖稳定的 setState / navigate / API，列定义无需随其重建
    // eslint-disable-next-line react-hooks/exhaustive-deps
  ], []);

  const detailItems: DescriptionItem[] = detail ? [
    { key: "requestAt", label: "时间", children: <LocalTime timestamp={detail.requestAt} /> },
    { key: "duration", label: "耗时", children: `${detail.durationMs}ms` },
    { key: "clientIp", label: "客户端 IP", children: detail.clientIp ? <CopyableText truncate monospace>{detail.clientIp}</CopyableText> : "-" },
    {
      key: "clientInfo",
      label: "客户端",
      span: 2,
      children: detail.clientInfo ? (() => {
        const browser = detail.clientInfo.browser.name ? `${detail.clientInfo.browser.name}${detail.clientInfo.browser.version ? ` ${detail.clientInfo.browser.version}` : ""}` : "";
        const os = detail.clientInfo.os.name ? `${detail.clientInfo.os.name}${detail.clientInfo.os.version ? ` ${detail.clientInfo.os.version}` : ""}` : "";
        const device = detail.clientInfo.device.type ? `${deviceTypeLabels[detail.clientInfo.device.type] || detail.clientInfo.device.type}${detail.clientInfo.device.brand || detail.clientInfo.device.model ? ` · ${[detail.clientInfo.device.brand, detail.clientInfo.device.model].filter(Boolean).join(" ")}` : ""}` : "";
        const parsed = detail.clientInfo.parseStatus === "parsed";
        const hasClientFields = Boolean(browser || os || device || (parsed && (detail.clientInfo.bot.isBot || detail.clientInfo.bot.name)));
        return <div className="grid gap-1">
          {browser ? <div>浏览器：{browser}</div> : null}
          {os ? <div>操作系统：{os}</div> : null}
          {device ? <div>设备：{device}</div> : null}
          <div>爬虫：{parsed ? (detail.clientInfo.bot.isBot ? detail.clientInfo.bot.name || "是" : "否") : "未解析"}</div>
          {!hasClientFields ? <div className="text-muted-foreground">客户端字段未识别</div> : null}
          <div>解析状态：{clientParseStatusText(detail.clientInfo.parseStatus)}</div>
        </div>;
      })() : "未解析"
    },
    { key: "userAgent", label: "原始 User-Agent", span: 2, children: detail.userAgent ? <CopyableText truncate monospace>{detail.userAgent}</CopyableText> : "-" },
    { key: "statusCode", label: "最终状态码", children: <Badge variant={statusVariant(detail.statusCode)}>{detail.statusCode}</Badge> },
    { key: "upstream", label: "上游状态码", children: detail.upstreamStatusCode ? <Badge variant={statusVariant(detail.upstreamStatusCode)}>{detail.upstreamStatusCode}</Badge> : "-" },
    { key: "source", label: "状态来源", children: <Badge variant={sourceVariant(detail.statusSource)}>{formatSource(detail.statusSource)}</Badge> },
    { key: "method", label: "方法", children: detail.method },
    { key: "protocol", label: "协议", children: detail.protocol },
    { key: "host", label: "Host", children: detail.host },
    { key: "path", label: "Path", children: detail.path },
    { key: "query", label: "Query", span: 2, children: detail.queryString ? <CopyableText truncate monospace>{detail.queryString}</CopyableText> : "-" },
    { key: "url", label: "URL", span: 2, children: detail.url ? <CopyableText truncate monospace>{detail.url}</CopyableText> : "-" },
    { key: "errorCategory", label: "错误分类", children: formatErrorCategory(detail.errorCategory) },
    ...(detail.blacklistScope || blacklistScopeText(detail.errorCategory) ? [{ key: "blacklistScope", label: "访问控制范围", children: detail.errorCategory === "SiteIPWhitelist" ? "站点白名单" : detail.blacklistScope === "gateway" ? "网关黑名单" : detail.blacklistScope === "site" ? "站点黑名单" : blacklistScopeText(detail.errorCategory) }] : []),
    ...(detail.blacklistCidr ? [{ key: "blacklistCidr", label: "命中 CIDR", children: detail.blacklistCidr }] : []),
    ...(detail.blacklistRuleId ? [{ key: "blacklistRuleId", label: "规则 ID", children: detail.blacklistRuleId }] : []),
    { key: "errorCode", label: "错误代码", children: detail.errorCode || "-" },
    { key: "traceId", label: "Trace ID", span: 2, children: detail.traceId ? <CopyableText truncate monospace>{detail.traceId}</CopyableText> : "-" },
    { key: "proxyStage", label: "代理阶段", children: formatStage(detail.proxyStage) },
    { key: "exceptionStage", label: "异常阶段", children: formatStage(detail.exceptionStage, exceptionStageText) },
    { key: "forwarderError", label: "Forwarder Error", span: 2, children: detail.forwarderError || "-" }
  ] : [];

  const content = <>
      <DataToolbar>
          <DateTimeRangePicker
            className="w-[308px]"
            aria-label="时间范围"
            placeholder="时间范围"
            value={timeRange}
            onValueChange={setTimeRange}
            presets={[3600, 86400, 604800].map((seconds) => ({ label: seconds === 3600 ? "近 1 小时" : seconds === 86400 ? "近 24 小时" : "近 7 天", value: { from: new Date(Date.now() - seconds * 1000), to: new Date() } }))}
          />
          {!fixedHost ? <Input className="w-[180px]" placeholder="域名" aria-label="域名" value={host} onChange={(event) => setHost(event.target.value)} /> : null}
          <form
            className="flex items-center gap-1"
            onSubmit={(event) => { event.preventDefault(); applyStatusCodePattern(statusCodePatternInput); }}
          >
            <Input
              className={`w-[190px] ${statusCodePatternInvalid ? "border-destructive" : ""}`}
              placeholder="最终状态码（如 4xx、4x3）"
              aria-label="最终状态码"
              aria-invalid={statusCodePatternInvalid || undefined}
              value={statusCodePatternInput}
              onChange={(event) => updateStatusCodePatternInput(event.target.value)}
            />
            <Button type="submit" variant="outline" size="icon" aria-label="按状态码查询">
              <Search className="size-4" aria-hidden="true" />
            </Button>
          </form>
          <InputNumber
            className="w-[120px]"
            min={100}
            max={999}
            step={1}
            placeholder="上游状态码"
            aria-label="上游状态码"
            value={upstreamStatusCode}
            onValueChange={(value) => setUpstreamStatusCode(typeof value === "number" ? Math.round(value) : null)}
          />
          <ClearableSelect className="w-[140px]" placeholder="状态来源" value={statusSource} onChange={setStatusSource} options={statusSourceOptions} />
          <ClearableSelect className="w-[180px]" placeholder="错误分类" value={errorCategory} onChange={setErrorCategory} options={errorCategoryOptions} />
          <Input className="w-[150px]" placeholder="客户端 IP" aria-label="客户端 IP" value={clientIp} onChange={(event) => setClientIp(event.target.value)} />
          <Input className="w-[150px]" placeholder="浏览器" aria-label="客户端浏览器" value={clientBrowser} onChange={(event) => setClientBrowser(event.target.value)} />
          <Input className="w-[140px]" placeholder="操作系统" aria-label="客户端操作系统" value={clientOs} onChange={(event) => setClientOs(event.target.value)} />
          <ClearableSelect className="w-[130px]" placeholder="设备类型" value={clientDeviceType} onChange={(value) => setClientDeviceType(value || "")} options={["desktop", "mobile", "tablet", "console", "smarttv", "embedded", "unknown"].map((value) => ({ value, label: value }))} />
          <Input className="w-[140px]" placeholder="设备品牌/型号" aria-label="客户端设备" value={clientDevice} onChange={(event) => setClientDevice(event.target.value)} />
          <ClearableSelect className="w-[120px]" placeholder="爬虫" value={clientIsBot} onChange={(value) => setClientIsBot(value || "")} options={[{ value: "true", label: "是" }, { value: "false", label: "否" }]} />
          <Input className="w-[130px]" placeholder="爬虫名称" aria-label="爬虫名称" value={clientBotName} onChange={(event) => setClientBotName(event.target.value)} />
          <Input className="w-[160px]" placeholder="错误代码" aria-label="错误代码" value={errorCode} onChange={(event) => setErrorCode(event.target.value)} />
          <form
            className="flex items-center gap-1"
            onSubmit={(event) => { event.preventDefault(); forceRefreshTable((current) => current + 1); }}
          >
            <Input className="w-[220px]" placeholder="User-Agent" aria-label="User-Agent" value={userAgent} onChange={(event) => setUserAgent(event.target.value)} />
            <Button type="submit" variant="outline" size="icon" aria-label="按 User-Agent 查询">
              <Search className="size-4" aria-hidden="true" />
            </Button>
          </form>
          <Button variant="outline" onClick={() => forceRefreshTable((current) => current + 1)}>刷新</Button>
          <Button variant="outline" disabled={currentPageRecords.length === 0} onClick={exportCurrentPage}>
            <Download className="size-4" aria-hidden="true" />
            导出当前页
          </Button>
      </DataToolbar>
      <ServerDataTable<IRequestHistoryListItem>
        columns={columns}
        getRowId={(row) => String(row.id)}
        searchAction={requestHistorySearch}
        reloadKey={refreshTable}
        filter={externalFilterCondition}
        selectedRowKeys={selectedRowKeys}
        onSelectedRowKeysChange={setSelectedRowKeys}
        fillHeight={embedded ? undefined : "viewport"}
        fillHeightOffset={embedded ? undefined : 12}
        pinFirstColumn
        bulkActions={{
          selectionLabel: (count) => `已选择 ${count} 条请求`,
          actions: [{ key: "export", label: "导出所选", icon: <Download className="size-4" aria-hidden="true" />, onSelect: exportSelected }],
        }}
        onPageDataChange={handlePageDataChange}
      />

      <Sheet open={detailOpen} onOpenChange={setDetailOpen}>
        <SheetContent className="w-full overflow-y-auto text-sm sm:max-w-[760px]">
          <SheetHeader className="pe-8">
            <SheetTitle>请求诊断详情</SheetTitle>
            <SheetDescription className="sr-only">单条请求的状态、Header、异常与 Body 诊断信息。</SheetDescription>
          </SheetHeader>
          <div className="mt-4">
            {detailViewState === "loading" ? <div className="flex justify-center"><Spin /></div> : null}
            {detailViewState === "missing" ? <Empty description="该请求记录已不存在或已被清理" /> : null}
            {detailViewState === "detail" && detail ? (
              <>
                <Descriptions bordered column={2} items={detailItems} />

                <div className="mt-3">
                  <span className="font-semibold">请求 Header</span>
                  <div className="mt-1">{renderHeaders(detail.requestHeaders)}</div>
                </div>

                <div className="mt-3">
                  <span className="font-semibold">响应 Header</span>
                  <div className="mt-1">{renderHeaders(detail.responseHeaders)}</div>
                </div>

                {detail.exceptionType || detail.exceptionMessage ? (
                  <div className="mt-3">
                    <span className="font-semibold">异常信息</span>
                    <CodeBlock
                      tone="danger"
                      className="mt-1"
                      text={[detail.exceptionType, detail.exceptionMessage, detail.exceptionStackTrace].filter(Boolean).join("\n\n")}
                    />
                  </div>
                ) : null}

                <BodyBlock
                  title="Request Body"
                  value={detail.requestBodyBase64}
                  truncated={detail.requestBodyTruncated}
                  emptyText="该请求未采集 Request Body，可能没有正文或内容类型不在采集范围内。"
                />
                <ResponseBodyBlock
                  value={detail.responseBodyBase64}
                  headers={detail.responseHeaders}
                  truncated={detail.responseBodyTruncated}
                  statusCode={detail.statusCode}
                />
              </>
            ) : null}
          </div>
        </SheetContent>
      </Sheet>
      <IPProfileDrawer
        open={profileOpen}
        loading={profileLoading}
        profile={profile}
        error={profileError}
        onClose={() => setProfileOpen(false)}
        onBlacklist={addToBlacklist}
        websiteId={websiteId}
        siteLabel={fixedHost?.trim() || host.trim() || (websiteId ? `站点 ${websiteId}` : undefined)}
        defaultTargetScope={websiteId ? "site" : "gateway"}
      />
      <BlacklistScopeDialog
        open={pendingQuickBlock !== null}
        cidr={pendingQuickBlock || ""}
        entryLabel="IP"
        siteId={websiteId}
        siteLabel={fixedHost?.trim() || host.trim() || (websiteId ? `站点 ${websiteId}` : undefined)}
        defaultScope={websiteId ? "site" : "gateway"}
        onClose={() => setPendingQuickBlock(null)}
        onConfirm={(target) => addToBlacklist(pendingQuickBlock || "", "ip", target)}
      />
    </>;
  if (embedded) {
    return <SectionCard title="请求追踪" description={`完整追踪记录已限定为 ${fixedHost ?? "当前站点"}。`}><div className="flex flex-col gap-4">{content}</div></SectionCard>;
  }
  return <WorkbenchPage eyebrow="ANALYTICS / REQUEST TRACE" title="请求追踪" description="全局请求排查：已知 IP、状态码或错误码时直接搜索；查看单个站点的请求请从站点进入。">{content}</WorkbenchPage>;
};

export default RequestHistoryList;
