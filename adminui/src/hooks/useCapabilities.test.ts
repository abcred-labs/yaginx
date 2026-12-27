import { describe, expect, it } from "vitest";
import fs from "node:fs";
import path from "node:path";

const readSrc = (relPath: string) =>
  fs.readFileSync(path.resolve(__dirname, "..", relPath), "utf8");

describe("dual-mode capability gating contracts", () => {
  it("RootAuthProvider waits for authReady and token before enabling CapabilitiesProvider", () => {
    const src = readSrc("layouts/RootAuthProvider.tsx");
    expect(src).toContain("accessStore.authReady && isAuthorized && Boolean(accessStore.token)");
    expect(src).toContain("<CapabilitiesProvider enabled={capabilitiesEnabled}>");
  });

  it("useCapabilities handles 401 self-heal and never falls back to Postgres on error", () => {
    const src = readSrc("hooks/useCapabilities.tsx");
    expect(src).toContain("ensureFreshToken()");
    expect(src).toContain('setStatus("error")');
    expect(src).toContain('status === "ready" ? Boolean(capabilities.features[feature]) : false');
  });

  it("UserLayout blocks Outlet until capabilities are ready and renders retry on error", () => {
    const src = readSrc("layouts/UserLayout.tsx");
    expect(src).toContain("capabilitiesStatus === 'idle' || capabilitiesStatus === 'loading'");
    expect(src).toContain("capabilitiesStatus === 'error'");
    expect(src).toContain("reloadCapabilities");
  });

  it("Websites List recomputes columns when analyticsEnabled changes", () => {
    const src = readSrc("pages/Websites/List.tsx");
    expect(src).toMatch(/\],\s*\[analyticsEnabled\]\);/);
  });

  it("Websites router gates both analytics and history sub-routes behind FeatureGate", () => {
    const src = readSrc("pages/Websites/index.tsx");
    expect(src).toContain('<FeatureGate feature="analytics"');
    expect(src).toContain('<FeatureGate feature="requestHistory"');
  });
});
