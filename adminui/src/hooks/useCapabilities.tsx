import React, { createContext, useCallback, useContext, useEffect, useMemo, useState } from "react";
import {
  DEFAULT_POSTGRES_CAPABILITIES,
  getSystemCapabilities,
  type SystemCapabilities,
  type SystemFeatures,
} from "@/api/capabilities";
import { useAccessStore } from "@/store/accessStore";

export type CapabilitiesStatus = "idle" | "loading" | "ready" | "error";

export interface CapabilitiesContextValue {
  capabilities: SystemCapabilities;
  status: CapabilitiesStatus;
  loaded: boolean;
  error: string | null;
  isLiteMode: boolean;
  hasFeature: (feature: keyof SystemFeatures) => boolean;
  reload: () => void;
}

const DEFAULT_VALUE: CapabilitiesContextValue = {
  capabilities: DEFAULT_POSTGRES_CAPABILITIES,
  status: "idle",
  loaded: false,
  error: null,
  isLiteMode: false,
  hasFeature: (feature) => DEFAULT_POSTGRES_CAPABILITIES.features[feature],
  reload: () => {},
};

const CapabilitiesContext = createContext<CapabilitiesContextValue>(DEFAULT_VALUE);

async function fetchCapabilitiesWithSelfHeal(): Promise<SystemCapabilities> {
  let res = await getSystemCapabilities();
  if (res?.code === 401 && useAccessStore.getState().hasValidSession()) {
    const refreshed = await useAccessStore.getState().ensureFreshToken();
    if (refreshed) {
      res = await getSystemCapabilities();
    }
  }
  if (res?.code === 200 && res.data?.storageDriver && res.data?.features) {
    return res.data;
  }
  throw new Error(res?.errMsg || res?.msg || `无法获取网关运行能力（HTTP ${res?.code ?? "未知"}）`);
}

export const CapabilitiesProvider: React.FC<{
  enabled: boolean;
  children: React.ReactNode;
}> = ({ enabled, children }) => {
  const [capabilities, setCapabilities] = useState<SystemCapabilities>(DEFAULT_POSTGRES_CAPABILITIES);
  const [status, setStatus] = useState<CapabilitiesStatus>("idle");
  const [error, setError] = useState<string | null>(null);
  const [nonce, setNonce] = useState(0);

  const reload = useCallback(() => {
    setNonce((current) => current + 1);
  }, []);

  useEffect(() => {
    if (!enabled) {
      setCapabilities(DEFAULT_POSTGRES_CAPABILITIES);
      setStatus("idle");
      setError(null);
      return;
    }
    let cancelled = false;
    setStatus("loading");
    setError(null);
    fetchCapabilitiesWithSelfHeal()
      .then((data) => {
        if (cancelled) return;
        setCapabilities(data);
        setStatus("ready");
      })
      .catch((err) => {
        if (cancelled) return;
        setError(err instanceof Error ? err.message : "无法获取网关运行能力，请稍后重试。");
        setStatus("error");
      });
    return () => {
      cancelled = true;
    };
  }, [enabled, nonce]);

  const value = useMemo<CapabilitiesContextValue>(
    () => ({
      capabilities,
      status,
      loaded: status === "ready",
      error,
      isLiteMode: status === "ready" && capabilities.storageDriver === "sqlite",
      hasFeature: (feature) => (status === "ready" ? Boolean(capabilities.features[feature]) : false),
      reload,
    }),
    [capabilities, status, error, reload],
  );

  return <CapabilitiesContext.Provider value={value}>{children}</CapabilitiesContext.Provider>;
};

export const useCapabilities = (): CapabilitiesContextValue => useContext(CapabilitiesContext);
