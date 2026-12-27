import NoFound from '@/layouts/NoFond';
import React from 'react';
import { Navigate, Route, Routes, useParams } from 'react-router-dom';
import List from './List';
import { Create } from './Create';
import { Edit } from './Edit';
import WebsiteAnalytics from '@/pages/ResourceViews/WebsiteAnalytics';
import { FeatureGate } from '@/components/FeatureGate';
import Loading from '@/components/Loading';
import { useCapabilities } from '@/hooks/useCapabilities';

const WebsiteDetailRedirect: React.FC = () => {
  const { id = '' } = useParams();
  const { hasFeature, loaded } = useCapabilities();
  if (!loaded) return <Loading />;
  const target = hasFeature('analytics')
    ? `/website/${encodeURIComponent(id)}/analytics`
    : `/website/${encodeURIComponent(id)}`;
  return <Navigate to={target} replace />;
};

const WebsiteUpstreamsRedirect: React.FC = () => {
  const { id = '' } = useParams();
  return <Navigate to={`/website/${encodeURIComponent(id)}/routes`} replace />;
};

const WebsiteIndex: React.FC = () => {
  return (
      <Routes>
        <Route index element={<Navigate to="list" replace />} />
        <Route path="list" element={<List />} />
        <Route path="create" element={<Create />} />
        <Route path="view/:id" element={<WebsiteDetailRedirect />} />
        <Route
          path=":id/analytics"
          element={(
            <FeatureGate feature="analytics" title="站点流量分析">
              <WebsiteAnalytics />
            </FeatureGate>
          )}
        />
        <Route path=":id" element={<Edit />} />
        <Route path=":id/hosts" element={<Edit section="hosts" />} />
        <Route path=":id/upstreams" element={<WebsiteUpstreamsRedirect />} />
        <Route path=":id/routes" element={<Edit section="routes" />} />
        <Route path=":id/transforms" element={<Edit section="transforms" />} />
        <Route path=":id/responses" element={<Edit section="responses" />} />
        <Route path=":id/access" element={<Edit section="access" />} />
        <Route
          path=":id/history"
          element={(
            <FeatureGate feature="requestHistory" title="站点请求记录策略">
              <Edit section="history" />
            </FeatureGate>
          )}
        />
        <Route path="*" element={<NoFound />} />
      </Routes>
  )
}

export default WebsiteIndex;
