import { FetchJson } from '@/requests/FetchJson';
import type { LoginResponse } from '@/api/account';

export interface AuthMethodProvider {
  id: string;
  providerName: string;
  preset?: string;
  modes: string[];
}

export interface AuthMethodsResponse {
  passwordEnabled: boolean;
  hidePasswordLogin: boolean;
  providers: AuthMethodProvider[];
}

export interface OIDCDeviceStartResponse {
  pollId: string;
  providerId: string;
  providerName: string;
  userCode: string;
  verificationUri: string;
  verificationUriComplete?: string;
  expiresIn: number;
  interval: number;
}

export interface OIDCDevicePollResponse {
  status: 'pending' | 'authenticated';
  interval?: number;
  login?: LoginResponse;
}

export interface OIDCAuthorizeResponse {
  authorizationUrl: string;
}

export interface OIDCProviderView {
  id: string;
  preset?: string;
  enabled: boolean;
  providerName: string;
  issuer: string;
  clientId: string;
  hasClientSecret: boolean;
  scopes: string[];
  loginMode: string;
  effectiveModes: string[];
  publicBaseUrl?: string;
  callbackUrl?: string;
  allowPrivateNetwork: boolean;
  accessPolicy: string;
  allowedEmails: string[];
  allowedRoles: string[];
}

export interface OIDCSettingsView {
  hidePasswordLogin: boolean;
  providers: OIDCProviderView[];
}

export interface OIDCProviderUpsert {
  id: string;
  preset?: string;
  enabled: boolean;
  providerName: string;
  issuer: string;
  clientId: string;
  clientSecret?: string;
  clearClientSecret?: boolean;
  scopes: string[];
  loginMode: string;
  publicBaseUrl?: string;
  allowPrivateNetwork: boolean;
  accessPolicy: string;
  allowedEmails: string[];
  allowedRoles: string[];
}

export interface OIDCSettingsUpsertRequest {
  hidePasswordLogin: boolean;
  providers: OIDCProviderUpsert[];
}

export interface OIDCTestResult {
  issuer: string;
  supportsDeviceFlow: boolean;
  supportsAuthCode: boolean;
  hasUserInfo: boolean;
  supportsRfc9207Iss: boolean;
  scopesSupported: string[];
}

export const getAuthMethods = () =>
  FetchJson<AuthMethodsResponse>({ url: '/api/account/auth_methods', method: 'GET', ignoreGlobalError: true });

export const startOIDCDevice = (data: { providerId: string; remember?: boolean }) =>
  FetchJson<OIDCDeviceStartResponse>({ url: '/api/account/oidc/device/start', method: 'POST', data });

export const pollOIDCDevice = (data: { pollId: string }) =>
  FetchJson<OIDCDevicePollResponse>({ url: '/api/account/oidc/device/poll', method: 'POST', data, ignoreGlobalError: true });

export const startOIDCAuthorize = (data: { providerId: string; redirect?: string; remember?: boolean }) =>
  FetchJson<OIDCAuthorizeResponse>({ url: '/api/account/oidc/authorize', method: 'POST', data });

export const getOIDCSettings = () =>
  FetchJson<OIDCSettingsView>({ url: '/api/system_setting/oidc', method: 'GET' });

export const saveOIDCSettings = (data: OIDCSettingsUpsertRequest) =>
  FetchJson<OIDCSettingsView>({ url: '/api/system_setting/oidc', method: 'POST', data });

export const testOIDCProvider = (data: { issuer: string; allowPrivateNetwork?: boolean }) =>
  FetchJson<OIDCTestResult>({ url: '/api/system_setting/oidc/test', method: 'POST', data });
