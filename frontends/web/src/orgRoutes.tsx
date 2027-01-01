/**
 * The `/o/$org` layout route (control-plane
 * docs/design/unified-shell-and-projects.md §3), as a factory so the route
 * tree (routes.tsx, on both hosts) and its tests mount the SAME definition:
 * its path, its beforeLoad, its pages for every answer.
 *
 *   /o/$org                 beforeLoad: resolveOrgRoute (lib/orgRouting.ts) —
 *                           the org, before any child loads; an org id → the
 *                           slug form; anyone else's or no such org → the one
 *                           "no access" page. Nothing takes effect until the
 *                           navigation commits (lib/routeOrg.ts).
 *     …                     the org's pages (routes.tsx, createOrgScopedRoutes)
 *
 * Always mounted, whatever the flag `web.org_routes` says (D12): an org URL
 * never 404s, and turning the flag off is the rollback.
 *
 * No access, signed out, or a membership list that failed: the layout renders
 * its own page and no child, and every child `beforeLoad` under it is
 * memberOnly (lib/routeOrg.ts), so nothing below can redirect the URL away.
 */

import { useLayoutEffect, type ComponentType, type ReactNode } from 'react'
import { createRoute, Navigate, useRouterState, type AnyRoute } from '@tanstack/react-router'

import { LoadingSpinner } from './components/Layout/LoadingSpinner'
import { OrgLayout } from './components/Orgs/OrgLayout'
import { defaultOrgRoutingDeps, resolveOrgRoute, type OrgRoutingDeps } from './lib/orgRouting'
import { homePath } from './lib/paths'
import { inOrgOfPath } from './lib/paths/org'
import { currentRouteOrgEpoch, ORG_ROUTE_ID, presentRouteOrgScope, settleRouteOrgScope, useRouteOrgScope, type OrgRouteContext, type OrgRouteState } from './lib/routeOrg'

export interface OrgLayoutRouteOptions {
  /** The shell's sign-in guard, around the pages the layout renders itself. */
  Guard: ComponentType<{ children: ReactNode }>
  /** What the resolution reads; tests swap it. */
  deps?: OrgRoutingDeps
}

/**
 * The layout's answer once the page's org scope agrees with it, else null: a
 * page must not render, and send its first requests, while the scope still
 * says pending or refused. A slow answer arrives after the router's commit
 * hooks ran, so it is settled here (lib/routeOrg.ts).
 */
function useSettledOrgRoute({ orgRoute, orgRouteEpoch }: OrgRouteContext): OrgRouteState | null {
  const scope = useRouteOrgScope((s) => s.scope.kind)
  useLayoutEffect(settleRouteOrgScope, [orgRoute, orgRouteEpoch, scope])
  if (scope === 'pending' || orgRouteEpoch !== currentRouteOrgEpoch()) return null
  if (orgRoute.kind === 'member' && scope === 'denied') return null
  return orgRoute
}

/**
 * The spinner of an org page that loads slowly. The router shows it without
 * running its commit hooks, so the page's org scope moves to it from here, and
 * again when a second navigation keeps the spinner up (lib/routeOrg.ts).
 */
function OrgPending() {
  const shown = useRouterState({ select: (s) => s.matches.find((match) => match.routeId === ORG_ROUTE_ID)?.id })
  useLayoutEffect(presentRouteOrgScope, [shown])
  return <LoadingSpinner />
}

export function createOrgLayoutRoute<TParent extends AnyRoute>(getParentRoute: () => TParent, { Guard, deps = defaultOrgRoutingDeps }: OrgLayoutRouteOptions) {
  const route = createRoute({
    getParentRoute,
    path: ORG_ROUTE_ID,
    beforeLoad: ({ params, location, preload }) => resolveOrgRoute(params.org, location, { preload, deps }),
    pendingComponent: OrgPending,
    component: function OrgLayoutRoute() {
      const orgRoute = useSettledOrgRoute(route.useRouteContext() as OrgRouteContext)
      if (!orgRoute) return <LoadingSpinner />
      return <OrgLayout state={orgRoute} Guard={Guard} />
    },
    // A path under the org that this host does not mount: the org's home in a
    // member org; the layout's own page (no access, sign in) otherwise, never
    // a redirect out of it.
    notFoundComponent: function OrgNotFound() {
      const orgRoute = useSettledOrgRoute(route.useRouteContext() as OrgRouteContext)
      const pathname = useRouterState({ select: (s) => s.location.pathname })
      if (!orgRoute) return <LoadingSpinner />
      if (orgRoute.kind === 'member') return <Navigate to={inOrgOfPath(pathname, homePath())} replace />
      return <OrgLayout state={orgRoute} Guard={Guard} />
    },
  })
  return route
}
