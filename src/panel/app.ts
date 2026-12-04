import { routes as dataRoutes } from './data.js';
import { routes as jobRoutes } from './jobs.js';
import { json, type PanelContext, type Route } from './route.js';

/** Routes that belong to the panel itself rather than to a feature. */
function coreRoutes(ctx: PanelContext): Route[] {
  return [
    {
      method: 'GET',
      path: '/api/ping',
      handle: () => json({ ok: true, version: ctx.version, cwd: ctx.cwd }),
    },
  ];
}

/**
 * The panel's whole route table. Each feature lives in its own module and is
 * added here by name, so the modules can grow independently.
 */
export function buildRoutes(ctx: PanelContext): Route[] {
  return [...coreRoutes(ctx), ...dataRoutes(ctx), ...jobRoutes(ctx)];
}
