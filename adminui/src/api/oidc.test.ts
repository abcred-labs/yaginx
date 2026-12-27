import { describe, expect, it } from 'vitest';
import { filterMenusByCapabilities, menus } from '@/router/menu';

describe('OIDC SSO navigation visibility', () => {
  it('shows /systems/oidc in both PostgreSQL Full Mode and SQLite Lite Mode', () => {
    const pgMenus = filterMenusByCapabilities(menus, {
      storageDriver: 'postgres',
      features: {
        multiNode: true,
        analytics: true,
        requestHistory: true,
        systemErrors: true,
        databaseDiagnostics: true,
        migrateToPostgres: false,
      },
    });
    const liteMenus = filterMenusByCapabilities(menus, {
      storageDriver: 'sqlite',
      features: {
        multiNode: false,
        analytics: false,
        requestHistory: false,
        systemErrors: false,
        databaseDiagnostics: false,
        migrateToPostgres: true,
      },
    });

    const hasOidc = (items: typeof menus) =>
      items.some((group) => group.children?.some((child) => child.path === '/systems/oidc'));

    expect(hasOidc(pgMenus)).toBe(true);
    expect(hasOidc(liteMenus)).toBe(true);
  });
});
