import NoFound from '@/layouts/NoFond';
import React from 'react';
import { Navigate, Route, Routes, useParams } from 'react-router-dom';
// import TenantList from './TenantList';
// import TenantEdit from './TenantEdit';
// import TenantCreate from './TenantCreate';
// import TenantView from './TenantView';

const WebDomainIndex: React.FC = () => {
  return (
      <Routes>
        <Route index element={<Navigate to="/resource/hosts" replace />} />
        <Route path="catalog" element={<Navigate to="/resource/hosts" replace />} />
        <Route path="view/:host" element={<LegacyDomainViewRedirect />} />
        <Route path="list" element={<Navigate to="/resource/hosts" replace />} />
        <Route path="*" element={<NoFound />} />
      </Routes>
  )
}

const LegacyDomainViewRedirect: React.FC = () => {
  const { host = '' } = useParams();
  return <Navigate to={`/resource/hosts/view/${encodeURIComponent(decodeURIComponent(host))}`} replace />;
};

export default WebDomainIndex;
