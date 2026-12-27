import { Button, DropdownMenu, DropdownMenuContent, DropdownMenuRadioGroup, DropdownMenuRadioItem, DropdownMenuTrigger } from "@modra/react";
import { ChevronDown, Spinner } from "@/ui/icons";
import dayjs from "dayjs";
import React, { useMemo, useState } from "react";
import { useNavigate } from "react-router-dom";
import { WorkbenchPage } from "@/ui/workbench";
import { MonDateTimeRange, MonSegmented, eyebrowClass, type MonDayjsRange, type MonRangePreset } from "@/ui/monParts";
import { AnalyticsDashboard } from "./AnalyticsDashboard";
import { LiteOverview } from "./LiteOverview";
import Loading from "@/components/Loading";
import { useCapabilities } from "@/hooks/useCapabilities";
import {
  AutoRefreshInterval,
  RefreshMode,
  RefreshRequestKind,
  autoRefreshIntervals,
  createAutoRefreshMode,
  createManualRefreshMode,
  isAutoRefreshInterval,
  refreshButtonText
} from "./refreshMode";

const windowOptions = [
  { label: "15 分钟", value: 15 * 60 },
  { label: "1 小时", value: 60 * 60 },
  { label: "24 小时", value: 24 * 60 * 60 }
];

const Home: React.FC = () => {
  const { isLiteMode, loaded } = useCapabilities();
  const navigate = useNavigate();
  const [range, setRange] = useState(60 * 60);
  const [customRange, setCustomRange] = useState<MonDayjsRange | null>(null);
  const [selectedDomain, setSelectedDomain] = useState<string>();
  const [refreshRequest, setRefreshRequest] = useState({ key: 0, kind: "manual" as RefreshRequestKind });
  const [refreshMode, setRefreshMode] = useState<RefreshMode>(createManualRefreshMode);
  const [isAutoRefreshing, setIsAutoRefreshing] = useState(false);
  const autoRefreshSeconds = refreshMode.kind === "auto" ? refreshMode.seconds : undefined;

  const requestRefresh = (kind: RefreshRequestKind) => {
    setRefreshRequest((current) => ({ key: current.key + 1, kind }));
  };

  const handlePrimaryRefresh = () => {
    setRefreshMode(createManualRefreshMode());
    setIsAutoRefreshing(false);
    requestRefresh("manual");
  };

  const handleRefreshMenuClick = (key: string) => {
    const seconds = Number(key);
    if (!isAutoRefreshInterval(seconds)) {
      return;
    }
    setRefreshMode(createAutoRefreshMode(seconds as AutoRefreshInterval));
    requestRefresh("auto");
  };

  const customWindow = useMemo(() => {
    if (!customRange?.[0] || !customRange[1]) return undefined;
    const from = Math.floor(customRange[0].valueOf() / 1000);
    const to = Math.floor(customRange[1].valueOf() / 1000);
    return to > from ? { from, to } : undefined;
  }, [customRange]);

  const rangePresets = useMemo<MonRangePreset[]>(() => {
    const end = dayjs().startOf("minute");
    return windowOptions.map((option) => ({
      label: `近 ${option.label}`,
      value: [end.subtract(option.value, "second"), end],
    }));
  }, [refreshRequest.key]);

  const handlePresetChange = (value: number) => {
    setRange(value);
    setCustomRange(null);
  };

  const activeWindowLabel = customWindow && customRange?.[0] && customRange[1]
    ? `${customRange[0].format("MM-DD HH:mm")} ~ ${customRange[1].format("MM-DD HH:mm")}`
    : windowOptions.find((item) => item.value === range)?.label;

  if (!loaded) {
    return <Loading />;
  }

  if (isLiteMode) {
    return <LiteOverview />;
  }

  return (
    <WorkbenchPage
      eyebrow="GATEWAY / CANONICAL TRAFFIC"
      title="网关流量概览"
      description="聚焦实时态势、核心 KPI 与基础设施健康；长周期趋势与 Host 排行统一在流量分析中查看。"
      extra={<>
        <MonSegmented options={windowOptions} value={customWindow ? -1 : range} onChange={handlePresetChange} ariaLabel="统计窗口" />
        <MonDateTimeRange
          ariaLabel="统计时间范围"
          className="w-[308px] max-w-[calc(100vw-56px)]"
          presets={rangePresets}
          value={customRange}
          onChange={setCustomRange}
        />
        <div className="inline-flex">
          <Button variant="outline" className="rounded-r-none" onClick={handlePrimaryRefresh}>
            {refreshMode.kind === "auto" && isAutoRefreshing
              ? <><Spinner className="size-4 animate-spin" aria-hidden="true" /> {refreshButtonText(refreshMode, isAutoRefreshing)}</>
              : refreshButtonText(refreshMode, isAutoRefreshing)}
          </Button>
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button variant="outline" size="icon" className="-ml-px rounded-l-none" aria-label="自动刷新间隔">
                <ChevronDown className="size-4" aria-hidden="true" />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end">
              <DropdownMenuRadioGroup value={autoRefreshSeconds ? String(autoRefreshSeconds) : ""} onValueChange={handleRefreshMenuClick}>
                {autoRefreshIntervals.map((seconds) => (
                  <DropdownMenuRadioItem key={seconds} value={String(seconds)}>{`每 ${seconds} 秒自动刷新`}</DropdownMenuRadioItem>
                ))}
              </DropdownMenuRadioGroup>
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
      </>}
    >
      <div className="flex flex-wrap items-center justify-between gap-3 rounded-md border border-border bg-card px-5 py-4 text-foreground max-md:px-4">
        <div>
          <span className={`${eyebrowClass} inline-flex items-center gap-1.5 before:size-1.5 before:rounded-full before:bg-success before:content-['']`}>单一数据源</span>
          <h3 className="mb-1 mt-1 text-lg font-semibold tracking-tight">请求信号正在汇聚</h3>
          <p className="m-0 max-w-[720px] text-[13px] text-muted-foreground">
            当前窗口：{activeWindowLabel}{selectedDomain ? ` · 已聚焦 ${selectedDomain}` : " · 全部域名"}
          </p>
        </div>
        <Button variant="link" size="sm" onClick={() => navigate("/monitor/traffic/request-trend")}>
          查看 7 天 / 30 天长周期趋势 →
        </Button>
      </div>
      <AnalyticsDashboard
        range={range}
        customWindow={customWindow}
        refreshKey={refreshRequest.key}
        refreshKind={refreshRequest.kind}
        autoRefreshSeconds={autoRefreshSeconds}
        selectedDomain={selectedDomain}
        onSelectedDomainChange={setSelectedDomain}
        onAutoRefreshLoadingChange={setIsAutoRefreshing}
      />
    </WorkbenchPage>
  );
};

export default Home;
