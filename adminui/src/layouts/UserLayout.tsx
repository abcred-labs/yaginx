import { AppShell, Button, Menu, Result, SiderCollapseButton, useSiderToggle } from '@modra/react';
import type { MenuItemType } from '@modra/react';
import React, { Suspense, useEffect, useMemo } from 'react';
import { Link, Navigate, Outlet, useLocation, useNavigate } from 'react-router-dom';
import { ErrorBoundary } from 'react-error-boundary';
import { IAuthContext, useAuth } from './RootAuthProvider';
import Loading from '@/components/Loading';
import ErrorFallback from '@/components/ErrorFallback';
import MenuIcon from '@/ui/menuIcons';
import SidebarAccount from './SidebarAccount';
import AppTopbar from './AppTopbar';
import { PageMetaProvider } from './PageMeta';
import { IMenuLink, filterMenusByCapabilities, menus } from '@/router/menu';
import { useCapabilities } from '@/hooks/useCapabilities';
import { SIDEBAR_COLLAPSED_STORAGE_KEY } from './sidebarPreference';
import { buildLoginRedirectPath } from '@/utils/safeRedirect';

const toLeaf = (item: IMenuLink, parentPath = ''): MenuItemType => {
  const targetPath = item.path.startsWith('/') ? item.path : `${parentPath}/${item.path}`;
  return {
    key: item.path,
    title: item.title,
    label: <Link to={targetPath}>{item.title}</Link>,
    icon: item.icon ? <MenuIcon name={item.icon} /> : undefined,
  };
};

const buildMenuItems = (items: IMenuLink[]): MenuItemType[] => items.map((section) =>
  section.children?.length
    ? {
      key: `group-${section.path}`,
      type: 'group',
      label: section.title,
      children: section.children.map((child) => toLeaf(child, section.path)),
    }
    : toLeaf(section));

const findSelectedKey = (pathname: string, keys: string[]): string | undefined => {
  const exact = keys.find((key) => key === pathname);
  if (exact) return exact;
  return keys
    .filter((key) => key !== '/' && pathname.startsWith(key))
    .sort((a, b) => b.length - a.length)[0];
};

const Brand: React.FC = () => {
  const { collapsed } = useSiderToggle();
  return (
    <div className={`flex items-center gap-2 px-3 ${collapsed ? 'flex-col justify-center py-2' : 'h-12 justify-between'}`}>
      <span className="truncate text-[15px] font-semibold tracking-[0.16em]" aria-label="YAGINX">
        {collapsed ? 'YG' : 'YAGINX'}
      </span>
      <SiderCollapseButton aria-label="切换导航" />
    </div>
  );
};

const UserLayout: React.FC = () => {
  const location = useLocation();
  const navigate = useNavigate();
  const { isAuthorized, authReady }: IAuthContext = useAuth();
  const { capabilities, status: capabilitiesStatus, error: capabilitiesError, reload: reloadCapabilities } = useCapabilities();
  const visibleMenus = useMemo(() => filterMenusByCapabilities(menus, capabilities), [capabilities]);
  const menuItems = useMemo(() => buildMenuItems(visibleMenus), [visibleMenus]);
  const menuKeys = useMemo(
    () => visibleMenus.flatMap((section) => (section.children?.length ? section.children : [section])).map((item) => item.path),
    [visibleMenus],
  );

  useEffect(() => {
    // 等静默刷新跑完再决定要不要踢到登录页：token 已经不在 localStorage 里了，
    // 挂载瞬间 isAuthorized 可能暂时是 false，但 refresh cookie 可能仍然有效。
    if (!authReady) return;
    if (!isAuthorized) {
      const redirect = buildLoginRedirectPath(location.pathname, location.search);
      navigate(`/login?redirect=${encodeURIComponent(redirect)}`, { replace: true });
    }
  }, [authReady, isAuthorized, navigate, location.pathname, location.search]);

  const selectedKey = useMemo(() => findSelectedKey(location.pathname, menuKeys), [location.pathname, menuKeys]);

  if (!authReady) {
    // 静默刷新还没跑完：不知道到底算不算登录，先别渲染任何东西，也别跳转。
    return <Loading />;
  }

  if (!isAuthorized) {
    const redirect = buildLoginRedirectPath(location.pathname, location.search);
    return <Navigate to={`/login?redirect=${encodeURIComponent(redirect)}`} replace />;
  }

  if (capabilitiesStatus === 'idle' || capabilitiesStatus === 'loading') {
    // 等待网关能力声明就绪后再挂载路由与菜单，避免轻量模式首帧误判并触发 501。
    return <Loading />;
  }

  if (capabilitiesStatus === 'error') {
    return (
      <div className="flex min-h-screen items-center justify-center p-6">
        <Result
          status="error"
          title="无法读取网关运行模式"
          subTitle={capabilitiesError ?? '获取 /api/system/capabilities 失败，请检查服务连接后重试。'}
          extra={<Button onClick={reloadCapabilities}>重试</Button>}
        />
      </div>
    );
  }

  return (
    <PageMetaProvider>
      <AppShell
        fullscreen
        brand={<span className="text-base font-semibold tracking-wider">YAGINX</span>}
        siderCollapsedStorageKey={SIDEBAR_COLLAPSED_STORAGE_KEY}
        siderTrigger={null}
        header={<AppTopbar />}
        sidebarHeader={<Brand />}
        sidebar={<Menu mode="inline" items={menuItems} selectedKeys={selectedKey ? [selectedKey] : []} />}
        sidebarFooter={<SidebarAccount />}
      >
        <div className="w-full p-3">
          <ErrorBoundary FallbackComponent={ErrorFallback} resetKeys={[location.pathname]} onReset={() => window.location.reload()}>
            <Suspense fallback={<Loading />}>
              <Outlet />
            </Suspense>
          </ErrorBoundary>
        </div>
      </AppShell>
    </PageMetaProvider>
  );
};

export default UserLayout;
