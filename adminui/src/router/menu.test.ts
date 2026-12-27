import { describe, expect, it } from "vitest";
import { LITE_SQLITE_CAPABILITIES } from "@/api/capabilities";
import { filterMenusByCapabilities, menus } from "./menu";

describe("management navigation", () => {
  it("exposes one canonical entry per responsibility", () => {
    const paths = menus.flatMap((section) => section.children?.map((child) => child.path) ?? [section.path]);
    expect(paths).toEqual(expect.arrayContaining([
      "/website",
      "/access-control/ip-blacklist",
      "/monitor/traffic/request-trend",
      "/monitor/requestHistory/list",
      "/resource/hosts",
      "/systems/oidc",
      "/systems/integrations",
      "/systems/account",
      "/systems/runtime",
      "/systems/nodes",
      "/systems/acme",
      "/systems/notifications",
      "/systems/database",
    ]));
    expect(new Set(paths).size).toBe(paths.length);
    expect(paths.some((path) => path.includes("hostTraffic"))).toBe(false);
  });

  it("hides postgres-only menus in SQLite Lite Mode", () => {
    const liteMenus = filterMenusByCapabilities(menus, LITE_SQLITE_CAPABILITIES);
    const paths = liteMenus.flatMap((section) => section.children?.map((child) => child.path) ?? [section.path]);
    expect(paths).not.toContain("/monitor/traffic/request-trend");
    expect(paths).not.toContain("/monitor/requestHistory/list");
    expect(paths).not.toContain("/systems/nodes");
    expect(paths).toContain("/website");
    expect(paths).toContain("/resource/hosts");
    expect(paths).toContain("/systems/database");
    const dbItem = liteMenus.flatMap((s) => s.children ?? []).find((c) => c.path === "/systems/database");
    expect(dbItem?.title).toBe("存储与升级");
  });
});
