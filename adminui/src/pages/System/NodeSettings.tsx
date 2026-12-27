import React from "react";
import SystemSetting from "./SystemSetting";
import { FeatureGate } from "@/components/FeatureGate";

const NodeSettings: React.FC = () => (
  <FeatureGate feature="multiNode" title="节点与发布管理">
    <SystemSetting section="nodes" />
  </FeatureGate>
);

export default NodeSettings;
