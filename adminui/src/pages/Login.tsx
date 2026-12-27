import {
  Alert, AlertDescription, AuthLayout, Button, Checkbox, Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle,
  Form, FormControl, FormField, FormItem, FormLabel, FormMessage, Input, Steps, StepsItem,
} from '@modra/react';
import { Lock, User } from '@/ui/icons';
import React, { useEffect, useRef, useState } from 'react';
import { useForm } from 'react-hook-form';
import { useNavigate, useSearchParams } from 'react-router-dom';
import { login, refreshToken, resetPasswordRecovery, startPasswordRecovery, verifyPasswordRecoveryEmail } from '@/api/account';
import {
  AuthMethodProvider, getAuthMethods, OIDCDeviceStartResponse, pollOIDCDevice, startOIDCAuthorize, startOIDCDevice,
} from '@/api/oidc';
import { useAuth } from '@/layouts/RootAuthProvider';
import { notifyError, notifySuccess } from '@/ui/notify';
import { isSafeRedirect } from '@/utils/safeRedirect';

const EMAIL_PATTERN = /^[^\s@]+@[^\s@]+\.[^\s@]+$/;

interface LoginValues {
  email: string;
  password: string;
  autoLogin: boolean;
}

interface RecoveryValues {
  accountEmail: string;
  email: string;
  code: string;
  newPassword: string;
  confirmPassword: string;
}

const RECOVERY_STEPS = ['账号', '验证邮箱', '设置新密码'];

function isSafeExternalAuthUrl(raw: string | undefined): boolean {
  if (!raw) return false;
  try {
    const parsed = new URL(raw);
    return parsed.protocol === 'https:' || (parsed.protocol === 'http:' && (parsed.hostname === '127.0.0.1' || parsed.hostname === 'localhost'));
  } catch {
    return false;
  }
}

const IconInput = React.forwardRef<HTMLInputElement, React.ComponentProps<typeof Input> & { icon: React.ReactNode }>(
  ({ icon, className, ...props }, ref) => (
    <div className="relative">
      <span className="pointer-events-none absolute inset-y-0 start-3 flex items-center text-muted-foreground">{icon}</span>
      <Input ref={ref} size="lg" className={`ps-9 ${className ?? ''}`} {...props} />
    </div>
  ),
);
IconInput.displayName = 'IconInput';

const PasswordRecoveryDialog: React.FC<{ open: boolean; onClose: () => void }> = ({ open, onClose }) => {
  const [step, setStep] = useState(0);
  const [loading, setLoading] = useState(false);
  const [recoveryId, setRecoveryId] = useState('');
  const [maskedEmail, setMaskedEmail] = useState('');
  const form = useForm<RecoveryValues>({
    defaultValues: { accountEmail: '', email: '', code: '', newPassword: '', confirmPassword: '' },
  });

  const close = () => {
    setStep(0);
    setRecoveryId('');
    setMaskedEmail('');
    form.reset();
    onClose();
  };

  const next = async () => {
    const fields: (keyof RecoveryValues)[][] = [['accountEmail'], ['email'], ['code', 'newPassword', 'confirmPassword']];
    if (!(await form.trigger(fields[step]))) return;
    const values = form.getValues();
    setLoading(true);
    try {
      if (step === 0) {
        const rsp = await startPasswordRecovery({ accountEmail: values.accountEmail });
        if (rsp && rsp.code === 200) {
          setRecoveryId(rsp.data.recoveryId);
          setMaskedEmail(rsp.data.maskedEmail);
          setStep(1);
        }
      } else if (step === 1) {
        const rsp = await verifyPasswordRecoveryEmail({ recoveryId, email: values.email });
        if (rsp && rsp.code === 200) {
          notifySuccess('验证码已发送', '请前往该账号的邮箱查收。');
          setStep(2);
        }
      } else {
        const rsp = await resetPasswordRecovery({
          recoveryId,
          code: values.code,
          newPassword: values.newPassword,
          confirmPassword: values.confirmPassword,
        });
        if (rsp && rsp.code === 200) {
          notifySuccess('密码已重置', '请使用新密码登录。');
          close();
        }
      }
    } finally {
      setLoading(false);
    }
  };

  return (
    <Dialog open={open} onOpenChange={(nextOpen) => { if (!nextOpen) close(); }}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>重置密码</DialogTitle>
        </DialogHeader>
        <Steps>
          {RECOVERY_STEPS.map((title, index) => (
            <StepsItem key={title} title={title} status={index < step ? 'complete' : index === step ? 'current' : 'pending'} />
          ))}
        </Steps>
        <Form {...form} layout="vertical">
          <form className="flex flex-col gap-4" onSubmit={(event) => { event.preventDefault(); void next(); }}>
            {step === 0 && (
              <FormField
                control={form.control}
                name="accountEmail"
                rules={{ required: '请输入账号邮箱' }}
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>账号邮箱</FormLabel>
                    <FormControl><Input {...field} placeholder="name@example.com" /></FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
            )}
            {step === 1 && (
              <>
                <p className="text-sm text-muted-foreground">请输入完整邮箱以验证：{maskedEmail}</p>
                <FormField
                  control={form.control}
                  name="email"
                  rules={{ required: '请输入完整邮箱' }}
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>完整邮箱</FormLabel>
                      <FormControl><Input {...field} placeholder="name@example.com" /></FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />
              </>
            )}
            {step === 2 && (
              <>
                <FormField
                  control={form.control}
                  name="code"
                  rules={{ required: '请输入验证码' }}
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>验证码</FormLabel>
                      <FormControl><Input {...field} placeholder="6 位验证码" maxLength={6} /></FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />
                <FormField
                  control={form.control}
                  name="newPassword"
                  rules={{ required: '请输入新密码' }}
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>新密码</FormLabel>
                      <FormControl><Input {...field} type="password" placeholder="新密码" autoComplete="new-password" /></FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />
                <FormField
                  control={form.control}
                  name="confirmPassword"
                  rules={{
                    required: '请再次输入新密码',
                    validate: (value, values) => value === values.newPassword || '两次输入的密码不一致',
                  }}
                  render={({ field }) => (
                    <FormItem>
                      <FormLabel>确认新密码</FormLabel>
                      <FormControl><Input {...field} type="password" placeholder="再次输入新密码" autoComplete="new-password" /></FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />
              </>
            )}
            <button type="submit" className="hidden" aria-hidden="true" tabIndex={-1} />
          </form>
        </Form>
        <DialogFooter>
          <Button variant="outline" onClick={close}>取消</Button>
          {step > 0 && <Button variant="outline" onClick={() => setStep((s) => s - 1)}>上一步</Button>}
          <Button loading={loading} onClick={() => void next()}>{step < 2 ? '继续' : '重置密码'}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
};

const Login: React.FC = () => {
  const [forgotOpen, setForgotOpen] = useState(false);
  const [ssoProviders, setSsoProviders] = useState<AuthMethodProvider[]>([]);
  const [hidePasswordLogin, setHidePasswordLogin] = useState(false);
  const [showEmergencyPassword, setShowEmergencyPassword] = useState(false);
  const [ssoBusyId, setSsoBusyId] = useState<string | null>(null);
  const [ssoError, setSsoError] = useState<string | null>(null);
  const [deviceSession, setDeviceSession] = useState<OIDCDeviceStartResponse | null>(null);
  const [deviceRemaining, setDeviceRemaining] = useState(0);
  const pollTimerRef = useRef<number | null>(null);
  const countdownTimerRef = useRef<number | null>(null);

  const { login: localLogin }: any = useAuth();
  const navigate = useNavigate();
  const [searchParams] = useSearchParams();
  const form = useForm<LoginValues>({ defaultValues: { email: '', password: '', autoLogin: false } });

  const clearDeviceTimers = () => {
    if (pollTimerRef.current !== null) {
      window.clearTimeout(pollTimerRef.current);
      pollTimerRef.current = null;
    }
    if (countdownTimerRef.current !== null) {
      window.clearInterval(countdownTimerRef.current);
      countdownTimerRef.current = null;
    }
  };

  useEffect(() => {
    let active = true;
    void getAuthMethods().then((rsp) => {
      if (!active || !rsp || rsp.code !== 200 || !rsp.data) return;
      setSsoProviders(rsp.data.providers ?? []);
      setHidePasswordLogin(Boolean(rsp.data.hidePasswordLogin));
    });
    return () => {
      active = false;
      clearDeviceTimers();
    };
  }, []);

  // Handle Authorization Code callback completion (/login?sso=complete) or error (/login?sso_error=...)
  useEffect(() => {
    const errParam = searchParams.get('sso_error');
    if (errParam) {
      setSsoError(errParam);
      return;
    }
    if (searchParams.get('sso') === 'complete') {
      let active = true;
      void refreshToken().then((rsp) => {
        if (!active) return;
        if (rsp && rsp.code === 200 && rsp.data?.token) {
          localLogin(rsp.data);
          const redirect = searchParams.get('redirect');
          navigate(isSafeRedirect(redirect) ? redirect : '/', { replace: true });
        } else {
          setSsoError('单点登录会话激活失败，请重试或检查管理地址 Cookie 策略。');
        }
      });
      return () => {
        active = false;
      };
    }
  }, [searchParams, localLogin, navigate]);

  const startDevicePolling = (session: OIDCDeviceStartResponse) => {
    clearDeviceTimers();
    setDeviceSession(session);
    setDeviceRemaining(session.expiresIn);

    countdownTimerRef.current = window.setInterval(() => {
      setDeviceRemaining((prev) => {
        if (prev <= 1) {
          clearDeviceTimers();
          setDeviceSession(null);
          setSsoError('授权码已过期，请重新发起单点登录。');
          return 0;
        }
        return prev - 1;
      });
    }, 1000);

    const schedulePoll = (delaySeconds: number) => {
      pollTimerRef.current = window.setTimeout(async () => {
        const rsp = await pollOIDCDevice({ pollId: session.pollId });
        if (!rsp) {
          clearDeviceTimers();
          setDeviceSession(null);
          setSsoError('单点登录轮询请求失败，请检查网络连接后重试。');
          return;
        }
        if (rsp.code !== 200) {
          clearDeviceTimers();
          setDeviceSession(null);
          setSsoError(rsp.errMsg || rsp.msg || '单点登录授权未通过。');
          return;
        }
        if (rsp.data.status === 'authenticated' && rsp.data.login) {
          clearDeviceTimers();
          setDeviceSession(null);
          localLogin(rsp.data.login);
          const redirect = searchParams.get('redirect');
          navigate(isSafeRedirect(redirect) ? redirect : '/', { replace: true });
          return;
        }
        const nextInterval = Math.max(2, rsp.data.interval || delaySeconds);
        schedulePoll(nextInterval);
      }, Math.max(2, delaySeconds) * 1000);
    };

    schedulePoll(session.interval || 5);
  };

  const handleSSOClick = async (provider: AuthMethodProvider, mode: string) => {
    setSsoError(null);
    setSsoBusyId(`${provider.id}:${mode}`);
    const remember = form.getValues('autoLogin');
    try {
      if (mode === 'auth_code') {
        const redirect = searchParams.get('redirect') ?? undefined;
        const rsp = await startOIDCAuthorize({ providerId: provider.id, redirect, remember });
        if (rsp && rsp.code === 200 && isSafeExternalAuthUrl(rsp.data.authorizationUrl)) {
          window.location.assign(rsp.data.authorizationUrl);
        }
      } else {
        const rsp = await startOIDCDevice({ providerId: provider.id, remember });
        if (rsp && rsp.code === 200 && rsp.data) {
          startDevicePolling(rsp.data);
        }
      }
    } finally {
      setSsoBusyId(null);
    }
  };

  const copyUserCode = async () => {
    if (!deviceSession) return;
    try {
      await navigator.clipboard.writeText(deviceSession.userCode);
      notifySuccess('已复制授权码', deviceSession.userCode);
    } catch {
      notifyError('复制失败', '请手动复制屏幕上的授权码。');
    }
  };

  const onSubmit = async (values: LoginValues) => {
    setSsoError(null);
    const rsp = await login({ email: values.email, password: values.password, remember: values.autoLogin });
    if (rsp === null || rsp.code !== 200) return;
    localLogin(rsp.data);
    const redirect = searchParams.get('redirect');
    navigate(isSafeRedirect(redirect) ? redirect : '/', { replace: true });
  };

  const passwordFormVisible = !hidePasswordLogin || showEmergencyPassword || ssoProviders.length === 0;
  const verificationLink = deviceSession
    ? (isSafeExternalAuthUrl(deviceSession.verificationUriComplete)
        ? deviceSession.verificationUriComplete
        : (isSafeExternalAuthUrl(deviceSession.verificationUri) ? deviceSession.verificationUri : undefined))
    : undefined;

  return (
    <>
      <AuthLayout title="YAGINX" description="网关运维控制台">
        <div className="flex flex-col gap-4">
          {ssoError && (
            <Alert variant="destructive">
              <AlertDescription>{ssoError}</AlertDescription>
            </Alert>
          )}

          {ssoProviders.length > 0 && (
            <div className="flex flex-col gap-2.5">
              {ssoProviders.map((provider) => {
                const primaryMode = provider.modes[0] || 'device';
                const secondaryMode = provider.modes.length > 1 ? provider.modes[1] : null;
                return (
                  <div key={provider.id} className="flex flex-col gap-1">
                    <Button
                      type="button"
                      size="lg"
                      variant={hidePasswordLogin ? 'default' : 'outline'}
                      loading={ssoBusyId === `${provider.id}:${primaryMode}`}
                      onClick={() => void handleSSOClick(provider, primaryMode)}
                    >
                      使用 {provider.providerName} 登录
                    </Button>
                    {secondaryMode && (
                      <button
                        type="button"
                        className="self-end text-xs text-muted-foreground hover:text-primary hover:underline"
                        onClick={() => void handleSSOClick(provider, secondaryMode)}
                      >
                        {secondaryMode === 'device' ? '改用设备码登录' : '改用标准跳转登录'}
                      </button>
                    )}
                  </div>
                );
              })}
            </div>
          )}

          {ssoProviders.length > 0 && passwordFormVisible && (
            <div className="relative my-1 flex items-center justify-center">
              <div className="w-full border-t border-border" />
              <span className="bg-card px-2 text-xs text-muted-foreground">或使用本地账号</span>
              <div className="w-full border-t border-border" />
            </div>
          )}

          {ssoProviders.length > 0 && !passwordFormVisible && (
            <button
              type="button"
              className="text-center text-xs text-muted-foreground hover:text-primary hover:underline"
              onClick={() => setShowEmergencyPassword(true)}
            >
              使用本地管理员账号应急登录
            </button>
          )}

          {passwordFormVisible && (
            <Form {...form} layout="vertical">
              <form className="flex flex-col gap-4" onSubmit={form.handleSubmit(onSubmit)} noValidate>
                <FormField
                  control={form.control}
                  name="email"
                  rules={{ required: '请输入邮箱地址', pattern: { value: EMAIL_PATTERN, message: '请输入有效的邮箱地址' } }}
                  render={({ field }) => (
                    <FormItem>
                      <FormControl>
                        <IconInput {...field} icon={<User className="size-4" />} type="email" placeholder="邮箱地址" aria-label="邮箱地址" autoComplete="username" />
                      </FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />
                <FormField
                  control={form.control}
                  name="password"
                  rules={{ required: '请输入密码' }}
                  render={({ field }) => (
                    <FormItem>
                      <FormControl>
                        <IconInput {...field} icon={<Lock className="size-4" />} type="password" placeholder="密码" aria-label="密码" autoComplete="current-password" />
                      </FormControl>
                      <FormMessage />
                    </FormItem>
                  )}
                />
                <div className="flex items-center justify-between text-sm">
                  <FormField
                    control={form.control}
                    name="autoLogin"
                    render={({ field }) => (
                      <label className="flex cursor-pointer items-center gap-2">
                        <Checkbox checked={field.value} onCheckedChange={(checked) => field.onChange(checked === true)} />
                        保持登录
                      </label>
                    )}
                  />
                  <button type="button" className="text-primary hover:underline" onClick={() => setForgotOpen(true)}>
                    重置密码
                  </button>
                </div>
                <Button type="submit" size="lg" loading={form.formState.isSubmitting}>登录</Button>
              </form>
            </Form>
          )}
        </div>
      </AuthLayout>

      <Dialog
        open={Boolean(deviceSession)}
        onOpenChange={(open) => {
          if (!open) {
            clearDeviceTimers();
            setDeviceSession(null);
          }
        }}
      >
        <DialogContent>
          <DialogHeader>
            <DialogTitle>{deviceSession?.providerName} 设备码授权登录</DialogTitle>
          </DialogHeader>
          {deviceSession && (
            <div className="flex flex-col gap-4">
              <p className="text-sm text-muted-foreground">
                点击下方按钮前往认证中心核对并确认授权码，确认后本页面将自动完成登录（剩余 {deviceRemaining} 秒）。
              </p>
              <div className="flex items-center justify-between rounded-lg border border-border bg-muted/40 px-4 py-3">
                <span className="font-mono text-2xl font-semibold tracking-widest">{deviceSession.userCode}</span>
                <Button type="button" variant="outline" size="sm" onClick={() => void copyUserCode()}>
                  复制授权码
                </Button>
              </div>
              {verificationLink && (
                <a
                  href={verificationLink}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="inline-flex h-10 items-center justify-center rounded-md bg-primary px-4 text-sm font-medium text-primary-foreground hover:opacity-90"
                >
                  前往认证中心确认授权
                </a>
              )}
              <p className="text-xs text-muted-foreground">正在等待认证中心授权确认…</p>
            </div>
          )}
          <DialogFooter>
            <Button
              variant="outline"
              onClick={() => {
                clearDeviceTimers();
                setDeviceSession(null);
              }}
            >
              取消
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <PasswordRecoveryDialog open={forgotOpen} onClose={() => setForgotOpen(false)} />
    </>
  );
};

export default Login;
