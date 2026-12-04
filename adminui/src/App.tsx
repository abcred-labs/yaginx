// App.tsx
import React, { Suspense, useMemo } from 'react';
import { HashRouter, useRoutes, type RouteObject } from 'react-router-dom';
import { ErrorBoundary } from 'react-error-boundary';
import routes, { IRouteConfig } from "./router/config";
import Loading from './components/Loading';
import ErrorFallback from './components/ErrorFallback';
import { RootAuthProvider } from './layouts/RootAuthProvider';
import NoFound from './layouts/NoFond';
import { AppearanceProvider } from './appearance';
import { ConfirmDialogHost, Toaster } from '@modra/react';

function buildRouteData(routeList?: IRouteConfig[]): RouteObject[] {
  if (routeList == null || routeList.length <= 0) {
    return [];
  }
  const built: RouteObject[] = routeList
    .filter((route): route is IRouteConfig & { element: NonNullable<IRouteConfig['element']> } => route.element !== undefined)
    .map((route) => {
      const Element = route.element;
      return {
        path: route.routePath,
        children: buildRouteData(route.children),
        element: <Element />,
      };
    });
  built.push({ path: '*', element: <NoFound />, children: [] });
  return built;
}

const RouteElement: React.FC = () => {
  const routeObjects = useMemo(() => buildRouteData(routes), []);
  return useRoutes(routeObjects);
};

const App: React.FC = () => {
  return (
    <AppearanceProvider>
      <ErrorBoundary FallbackComponent={ErrorFallback} onReset={() => window.location.reload()}>
        <Suspense fallback={<Loading />}>
          <HashRouter>
            <RootAuthProvider>
              <RouteElement />
            </RootAuthProvider>
          </HashRouter>
        </Suspense>
      </ErrorBoundary>
      <Toaster />
      <ConfirmDialogHost />
    </AppearanceProvider>
  );
};

export default App;
