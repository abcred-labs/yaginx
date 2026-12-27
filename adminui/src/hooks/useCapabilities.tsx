import React, { createContext, useContext, useEffect, useMemo, useState } from "react";
import {
  DEFAULT_POSTGRES_CAPABILITIES,
  getSystemCapabilities,
  type SystemCapabilities,
  type SystemFeatures,
} from "@/api/capabilities";

export interface CapabilitiesContextValue {
  capabilities: SystemCapabilities;
  loaded: boolean;
  isLiteMode: boolean;
  hasFeature: (feature: keyof SystemFeatures) => boolean;
}

const DEFAULT_VALUE: CapabilitiesContextValue = {
  capabilities: DEFAULT_POSTGRES_CAPABILITIES,
  loaded: false,
  isLiteMode: false,
  hasFeature: (feature) => DEFAULT_POSTGRES_CAPABILITIES.features[feature],
};

const CapabilitiesContext = createContext<CapabilitiesContextValue>(DEFAULT_VALUE);

export const CapabilitiesProvider: React.FC<{
  enabled: boolean;
  children: React.ReactNode;
}> = ({ enabled, children }) => {
  const [capabilities, setCapabilities] = useState<SystemCapabilities>(DEFAULT_POSTGRES_CAPABILITIES);
  const [loaded, setLoaded] = useState(false);

  useEffect(() => {
    if (!enabled) {
      setCapabilities(DEFAULT_POSTGRES_CAPABILITIES);
      setLoaded(false);
      return;
    }
    let cancelled = false;
    getSystemCapabilities()
      .then((res) => {
        if (cancelled) return;
        if (res?.code === 200 && res.data?.storageDriver && res.data?.features) {
          setCapabilities(res.data);
        }
        setLoaded(true);
      })
      .catch(() => {
        if (!cancelled) {
          setLoaded(true);
        }
      });
    return () => {
      cancelled = true;
    };
  }, [enabled]);

  const value = useMemo<CapabilitiesContextValue>(
    () => ({
      capabilities,
      loaded,
      isLiteMode: capabilities.storageDriver === "sqlite",
      hasFeature: (feature) => Boolean(capabilities.features[feature]),
    }),
    [capabilities, loaded],
  );

  return <CapabilitiesContext.Provider value={value}>{children}</CapabilitiesContext.Provider>;
};

export const useCapabilities = (): CapabilitiesContextValue => useContext(CapabilitiesContext);
