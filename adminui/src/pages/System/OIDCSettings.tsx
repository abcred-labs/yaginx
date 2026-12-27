import {
  Alert, AlertDescription, Badge, Button, Card, CardContent, CardDescription, CardHeader, CardTitle,
  Input, Label, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Switch, Textarea,
} from '@modra/react';
import React, { useEffect, useState } from 'react';
import {
  getOIDCSettings, OIDCProviderUpsert, OIDCTestResult, saveOIDCSettings, testOIDCProvider,
} from '@/api/oidc';
import { notifyError, notifySuccess } from '@/ui/notify';

interface EditableProvider {
  id: string;
  preset: string;
  enabled: boolean;
  providerName: string;
  issuer: string;
  clientId: string;
  clientSecret: string;
  hasClientSecret: boolean;
  clearClientSecret: boolean;
  scopesText: string;
  loginMode: string;
  publicBaseUrl: string;
  callbackUrl: string;
  allowPrivateNetwork: boolean;
  accessPolicy: string;
  allowedEmailsText: string;
  allowedRolesText: string;
}

const FEINIAN_PRESET: EditableProvider = {
  id: 'feinian-ids',
  preset: 'feinian-ids',
  enabled: false,
  providerName: 'Feinian IDS',
  issuer: 'https://ids.feinian.net',
  clientId: '',
  clientSecret: '',
  hasClientSecret: false,
  clearClientSecret: false,
  scopesText: 'openid, email, profile, roles',
  loginMode: 'auto',
  publicBaseUrl: '',
  callbackUrl: '',
  allowPrivateNetwork: false,
  accessPolicy: 'allowlist',
  allowedEmailsText: '',
  allowedRolesText: '',
};

function splitList(raw: string): string[] {
  return raw
    .split(/[\n,]+/)
    .map((item) => item.trim())
    .filter(Boolean);
}

const OIDCSettings: React.FC = () => {
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [hidePasswordLogin, setHidePasswordLogin] = useState(false);
  const [providers, setProviders] = useState<EditableProvider[]>([]);
  const [testingIndex, setTestingIndex] = useState<number | null>(null);
  const [testResults, setTestResults] = useState<Record<string, OIDCTestResult>>({});

  const load = async () => {
    setLoading(true);
    try {
      const rsp = await getOIDCSettings();
      if (rsp && rsp.code === 200 && rsp.data) {
        setHidePasswordLogin(Boolean(rsp.data.hidePasswordLogin));
        setProviders(
          (rsp.data.providers ?? []).map((p) => ({
            id: p.id,
            preset: p.preset || (p.id === 'feinian-ids' ? 'feinian-ids' : 'custom'),
            enabled: p.enabled,
            providerName: p.providerName,
            issuer: p.issuer,
            clientId: p.clientId,
            clientSecret: '',
            hasClientSecret: p.hasClientSecret,
            clearClientSecret: false,
            scopesText: (p.scopes ?? []).join(', '),
            loginMode: p.loginMode || 'auto',
            publicBaseUrl: p.publicBaseUrl || '',
            callbackUrl: p.callbackUrl || '',
            allowPrivateNetwork: p.allowPrivateNetwork,
            accessPolicy: p.accessPolicy || 'allowlist',
            allowedEmailsText: (p.allowedEmails ?? []).join('\n'),
            allowedRolesText: (p.allowedRoles ?? []).join('\n'),
          })),
        );
      }
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    void load();
  }, []);

  const updateProvider = (index: number, patch: Partial<EditableProvider>) => {
    setProviders((prev) => prev.map((item, i) => (i === index ? { ...item, ...patch } : item)));
  };

  const addCustomProvider = () => {
    let seq = providers.length + 1;
    let candidate = `custom-sso-${seq}`;
    const existingIds = new Set(providers.map((p) => p.id));
    while (existingIds.has(candidate)) {
      seq += 1;
      candidate = `custom-sso-${seq}`;
    }
    setProviders((prev) => [
      ...prev,
      {
        id: candidate,
        preset: 'custom',
        enabled: false,
        providerName: `自定义 SSO ${seq}`,
        issuer: '',
        clientId: '',
        clientSecret: '',
        hasClientSecret: false,
        clearClientSecret: false,
        scopesText: 'openid, email, profile',
        loginMode: 'auto',
        publicBaseUrl: '',
        callbackUrl: '',
        allowPrivateNetwork: false,
        accessPolicy: 'allowlist',
        allowedEmailsText: '',
        allowedRolesText: '',
      },
    ]);
  };

  const restoreFeinianPreset = () => {
    if (providers.some((p) => p.id === 'feinian-ids')) return;
    setProviders((prev) => [{ ...FEINIAN_PRESET }, ...prev]);
  };

  const removeProvider = (index: number) => {
    setProviders((prev) => prev.filter((_, i) => i !== index));
  };

  const handleTest = async (index: number) => {
    const target = providers[index];
    if (!target.issuer.trim()) {
      notifyError('请先填写 Issuer URL', '例如 https://ids.feinian.net');
      return;
    }
    setTestingIndex(index);
    try {
      const rsp = await testOIDCProvider({
        issuer: target.issuer.trim(),
        allowPrivateNetwork: target.allowPrivateNetwork,
      });
      if (rsp && rsp.code === 200 && rsp.data) {
        setTestResults((prev) => ({ ...prev, [target.id]: rsp.data }));
        notifySuccess('OIDC Discovery 检测成功', `Issuer: ${rsp.data.issuer}`);
      }
    } finally {
      setTestingIndex(null);
    }
  };

  const handleSave = async () => {
    setSaving(true);
    try {
      const payload: OIDCProviderUpsert[] = providers.map((p) => ({
        id: p.id.trim().toLowerCase(),
        preset: p.preset,
        enabled: p.enabled,
        providerName: p.providerName.trim(),
        issuer: p.issuer.trim(),
        clientId: p.clientId.trim(),
        clientSecret: p.clientSecret.trim() || undefined,
        clearClientSecret: p.clearClientSecret || undefined,
        scopes: splitList(p.scopesText),
        loginMode: p.loginMode,
        publicBaseUrl: p.publicBaseUrl.trim() || undefined,
        allowPrivateNetwork: p.allowPrivateNetwork,
        accessPolicy: p.accessPolicy,
        allowedEmails: splitList(p.allowedEmailsText),
        allowedRoles: splitList(p.allowedRolesText),
      }));
      const rsp = await saveOIDCSettings({ hidePasswordLogin, providers: payload });
      if (rsp && rsp.code === 200) {
        notifySuccess('单点登录配置已保存', '新配置已立即热生效，无需重启网关服务。');
        await load();
      }
    } finally {
      setSaving(false);
    }
  };

  const hasFeinian = providers.some((p) => p.id === 'feinian-ids');

  return (
    <div className="flex flex-col gap-6 p-6">
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div>
          <h1 className="text-xl font-semibold">单点登录 (OIDC SSO)</h1>
          <p className="text-sm text-muted-foreground">
            默认内置 Feinian IDS 配置，同时支持添加任意多个标准 OIDC / OAuth 2.0 提供方（兼容 PostgreSQL 与 SQLite 轻量模式）。
          </p>
        </div>
        <div className="flex items-center gap-2">
          {!hasFeinian && (
            <Button variant="outline" onClick={restoreFeinianPreset}>
              恢复 Feinian IDS 预设
            </Button>
          )}
          <Button variant="outline" onClick={addCustomProvider}>
            添加自定义 SSO
          </Button>
          <Button loading={saving} disabled={loading} onClick={() => void handleSave()}>
            保存全部配置
          </Button>
        </div>
      </div>

      <Alert>
        <AlertDescription>
          <strong>安全提示：</strong>当前 Yaginx 控制台所有登录账号均拥有完整网关管理员权限。请严格配置每个提供方的邮箱/角色白名单；对于内网 IP 或非标端口节点，推荐使用
          <strong> 设备码模式（Device Flow）</strong>，无需登记回调地址，多台网关可直接共用同一个 Public Client ID。
        </AlertDescription>
      </Alert>

      <Card>
        <CardContent className="flex items-center justify-between pt-6">
          <div>
            <div className="font-medium">登录页默认折叠本地密码表单</div>
            <div className="text-xs text-muted-foreground">
              仅当至少启用 1 个有效 SSO 提供方时生效；登录页始终保留“使用本地管理员账号应急登录”入口以防 IdP 故障锁死。
            </div>
          </div>
          <Switch checked={hidePasswordLogin} onCheckedChange={setHidePasswordLogin} />
        </CardContent>
      </Card>

      {loading ? (
        <div className="text-sm text-muted-foreground">正在加载 SSO 配置…</div>
      ) : (
        <div className="flex flex-col gap-4">
          {providers.map((p, index) => {
            const testRes = testResults[p.id];
            const computedCallback = p.publicBaseUrl.trim()
              ? `${p.publicBaseUrl.trim().replace(/\/+$/, '')}/api/account/oidc/callback`
              : '';
            return (
              <Card key={`${p.id}-${index}`}>
                <CardHeader className="flex flex-row items-start justify-between gap-4">
                  <div className="flex flex-col gap-1">
                    <div className="flex items-center gap-2">
                      <CardTitle className="text-base">{p.providerName || p.id}</CardTitle>
                      {p.preset === 'feinian-ids' && <Badge variant="secondary">内置预设</Badge>}
                      <Badge variant={p.enabled ? 'success' : 'outline'}>{p.enabled ? '已启用' : '未启用'}</Badge>
                    </div>
                    <CardDescription>Provider ID: {p.id}</CardDescription>
                  </div>
                  <div className="flex items-center gap-3">
                    <div className="flex items-center gap-2">
                      <Label>启用</Label>
                      <Switch checked={p.enabled} onCheckedChange={(checked) => updateProvider(index, { enabled: checked })} />
                    </div>
                    <Button variant="outline" size="sm" loading={testingIndex === index} onClick={() => void handleTest(index)}>
                      检测连接
                    </Button>
                    <Button variant="outline" size="sm" onClick={() => removeProvider(index)}>
                      删除
                    </Button>
                  </div>
                </CardHeader>
                <CardContent className="grid grid-cols-1 gap-4 md:grid-cols-2">
                  <div className="flex flex-col gap-1.5">
                    <Label>Provider ID（唯一标识）</Label>
                    <Input
                      value={p.id}
                      disabled={p.preset === 'feinian-ids'}
                      onChange={(e) => updateProvider(index, { id: e.target.value })}
                      placeholder="例如 keycloak"
                    />
                  </div>
                  <div className="flex flex-col gap-1.5">
                    <Label>按钮显示名称</Label>
                    <Input
                      value={p.providerName}
                      onChange={(e) => updateProvider(index, { providerName: e.target.value })}
                      placeholder="例如 Feinian IDS"
                    />
                  </div>
                  <div className="flex flex-col gap-1.5">
                    <Label>Issuer URL</Label>
                    <Input
                      value={p.issuer}
                      onChange={(e) => updateProvider(index, { issuer: e.target.value })}
                      placeholder="https://ids.feinian.net"
                    />
                  </div>
                  <div className="flex flex-col gap-1.5">
                    <Label>Client ID</Label>
                    <Input
                      value={p.clientId}
                      onChange={(e) => updateProvider(index, { clientId: e.target.value })}
                      placeholder="yaginx-console"
                    />
                  </div>
                  <div className="flex flex-col gap-1.5">
                    <Label>Client Secret（可选，Public Client 留空）</Label>
                    <div className="flex gap-2">
                      <Input
                        type="password"
                        value={p.clientSecret}
                        onChange={(e) => updateProvider(index, { clientSecret: e.target.value, clearClientSecret: false })}
                        placeholder={p.hasClientSecret ? '已配置密钥（留空保持不变）' : '留空即作为 Public Client'}
                      />
                      {p.hasClientSecret && (
                        <Button
                          type="button"
                          variant={p.clearClientSecret ? 'destructive' : 'outline'}
                          size="sm"
                          onClick={() => updateProvider(index, { clearClientSecret: !p.clearClientSecret, clientSecret: '' })}
                        >
                          {p.clearClientSecret ? '将清空' : '清空密钥'}
                        </Button>
                      )}
                    </div>
                  </div>
                  <div className="flex flex-col gap-1.5">
                    <Label>登录模式</Label>
                    <Select value={p.loginMode} onValueChange={(v) => updateProvider(index, { loginMode: v })}>
                      <SelectTrigger>
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        <SelectItem value="auto">自动（配固定域名走跳转，IP/端口走设备码）</SelectItem>
                        <SelectItem value="device">仅设备码登录（RFC 8628，零回调配置）</SelectItem>
                        <SelectItem value="auth_code">仅标准跳转（Authorization Code + PKCE）</SelectItem>
                        <SelectItem value="both">同时提供标准跳转与设备码</SelectItem>
                      </SelectContent>
                    </Select>
                  </div>
                  <div className="flex flex-col gap-1.5">
                    <Label>固定管理域名（可选，仅标准跳转模式需要）</Label>
                    <Input
                      value={p.publicBaseUrl}
                      onChange={(e) => updateProvider(index, { publicBaseUrl: e.target.value })}
                      placeholder="https://gw.example.com（内网 IP 请留空并走设备码）"
                    />
                    {computedCallback && (
                      <div className="flex items-center justify-between text-xs text-muted-foreground">
                        <span className="truncate">回调地址: {computedCallback}</span>
                        <button
                          type="button"
                          className="shrink-0 text-primary hover:underline"
                          onClick={() => {
                            void navigator.clipboard.writeText(computedCallback);
                            notifySuccess('已复制回调 URL', computedCallback);
                          }}
                        >
                          复制
                        </button>
                      </div>
                    )}
                  </div>
                  <div className="flex flex-col gap-1.5">
                    <Label>Scopes（逗号分隔）</Label>
                    <Input
                      value={p.scopesText}
                      onChange={(e) => updateProvider(index, { scopesText: e.target.value })}
                      placeholder="openid, email, profile, roles"
                    />
                  </div>
                  <div className="flex flex-col gap-1.5">
                    <Label>准入策略</Label>
                    <Select value={p.accessPolicy} onValueChange={(v) => updateProvider(index, { accessPolicy: v })}>
                      <SelectTrigger>
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        <SelectItem value="allowlist">白名单模式（推荐：命中邮箱或角色自动建号）</SelectItem>
                        <SelectItem value="existing_only">仅允许本地已存在账号</SelectItem>
                        <SelectItem value="any_authenticated">允许该 Client 任意认证用户（高风险）</SelectItem>
                      </SelectContent>
                    </Select>
                  </div>
                  <div className="flex items-center justify-between rounded-md border border-border px-3 py-2">
                    <div>
                      <div className="text-sm font-medium">允许连接私有内网 IdP</div>
                      <div className="text-xs text-muted-foreground">仅当 IdP 部署在 RFC1918 内网时开启</div>
                    </div>
                    <Switch
                      checked={p.allowPrivateNetwork}
                      onCheckedChange={(checked) => updateProvider(index, { allowPrivateNetwork: checked })}
                    />
                  </div>
                  <div className="flex flex-col gap-1.5">
                    <Label>允许登录的邮箱白名单（每行一个）</Label>
                    <Textarea
                      rows={3}
                      value={p.allowedEmailsText}
                      onChange={(e) => updateProvider(index, { allowedEmailsText: e.target.value })}
                      placeholder="ops@example.com"
                    />
                  </div>
                  <div className="flex flex-col gap-1.5">
                    <Label>允许登录的角色/组白名单（每行一个）</Label>
                    <Textarea
                      rows={3}
                      value={p.allowedRolesText}
                      onChange={(e) => updateProvider(index, { allowedRolesText: e.target.value })}
                      placeholder="yaginx-admin"
                    />
                  </div>

                  {testRes && (
                    <div className="col-span-full rounded-md border border-border bg-muted/30 p-3 text-xs">
                      <div className="font-medium">Discovery 检测通过：{testRes.issuer}</div>
                      <div className="mt-1 flex flex-wrap gap-2">
                        <Badge variant={testRes.supportsDeviceFlow ? 'success' : 'outline'}>
                          Device Flow: {testRes.supportsDeviceFlow ? '支持' : '不支持'}
                        </Badge>
                        <Badge variant={testRes.supportsAuthCode ? 'success' : 'outline'}>
                          PKCE Auth Code: {testRes.supportsAuthCode ? '支持' : '不支持'}
                        </Badge>
                        <Badge variant={testRes.hasUserInfo ? 'success' : 'outline'}>
                          UserInfo: {testRes.hasUserInfo ? '支持' : '无'}
                        </Badge>
                        <Badge variant={testRes.supportsRfc9207Iss ? 'success' : 'outline'}>
                          RFC 9207 iss: {testRes.supportsRfc9207Iss ? '支持' : '无'}
                        </Badge>
                      </div>
                    </div>
                  )}
                </CardContent>
              </Card>
            );
          })}
        </div>
      )}
    </div>
  );
};

export default OIDCSettings;
