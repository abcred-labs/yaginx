import { FetchJson } from "@/requests/FetchJson";
import type { IApiRspEnvelop } from "./apiTypes";

export type StorageDriver = "postgres" | "sqlite";

export interface SystemFeatures {
  multiNode: boolean;
  analytics: boolean;
  requestHistory: boolean;
  systemErrors: boolean;
  databaseDiagnostics: boolean;
  migrateToPostgres: boolean;
}

export interface SystemCapabilities {
  storageDriver: StorageDriver;
  features: SystemFeatures;
}

export const DEFAULT_POSTGRES_CAPABILITIES: SystemCapabilities = {
  storageDriver: "postgres",
  features: {
    multiNode: true,
    analytics: true,
    requestHistory: true,
    systemErrors: true,
    databaseDiagnostics: true,
    migrateToPostgres: false,
  },
};

export const LITE_SQLITE_CAPABILITIES: SystemCapabilities = {
  storageDriver: "sqlite",
  features: {
    multiNode: false,
    analytics: false,
    requestHistory: false,
    systemErrors: false,
    databaseDiagnostics: false,
    migrateToPostgres: true,
  },
};

export const getSystemCapabilities = async (): Promise<IApiRspEnvelop<SystemCapabilities>> => {
  return await FetchJson<SystemCapabilities>({
    url: "/api/system/capabilities",
    method: "GET",
    ignoreGlobalError: true,
  });
};
