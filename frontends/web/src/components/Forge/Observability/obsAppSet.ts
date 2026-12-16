// Copyright (c) 2026 Reliant Labs

/**
 * Observability answers read over a SET of apps (hooks/appSet.tsx), shaped as
 * one app's: the set's reads name every member (useSetScope), and their
 * answers carry each member's own environment ids and names. These map them
 * to what the one-app views compare with (the roster's merged env ids) and
 * name a thing two members both have `app/name`. Outside a set nothing calls
 * them, so one app's views are unchanged.
 */

import { appOfEnvId, canonicalEnvId, ownersOf, type AppSetValue } from "@/hooks/appSet";
import type { RPCCatalog, RPCMethod, ServiceGraph } from "@/services/controlPlane/observability/graphTypes";

/**
 * The service graph over a set: each node and edge in the set's environment,
 * and a node label two members both draw shown as its app's (`billing/api`),
 * so the same service of two apps is two named boxes, as two services of one
 * app are.
 */
export function setServiceGraph(set: AppSetValue, graph: ServiceGraph): ServiceGraph {
  const owners = ownersOf(graph.nodes, (node) => appOfEnvId(set, node.envId), (node) => node.label);
  return {
    ...graph,
    nodes: graph.nodes.map((node) => {
      const app = appOfEnvId(set, node.envId);
      const shared = !!app && (owners.get(node.label)?.size ?? 0) > 1;
      return { ...node, envId: canonicalEnvId(set, node.envId), label: shared ? `${app}/${node.label}` : node.label };
    }),
    edges: graph.edges.map((edge) => ({ ...edge, envId: canonicalEnvId(set, edge.envId) })),
  };
}

/**
 * The RPC catalog over a set: a method is its id (what every read and link
 * names), so the members serving one are one row, its traffic added up, its
 * latency the busiest member's; a declared catalog names the set's environment.
 */
export function setRpcCatalog(set: AppSetValue, catalog: RPCCatalog): RPCCatalog {
  const byId = new Map<string, RPCMethod>();
  for (const method of catalog.methods) {
    const held = byId.get(method.id);
    if (!held) {
      byId.set(method.id, method);
      continue;
    }
    const busier = method.observedCount > held.observedCount ? method : held;
    byId.set(method.id, {
      ...busier,
      processIds: [...new Set([...held.processIds, ...method.processIds])],
      observedCount: held.observedCount + method.observedCount,
      faults: held.faults + method.faults,
      userOutcomes: held.userOutcomes + method.userOutcomes,
    });
  }
  return {
    ...catalog,
    methods: [...byId.values()],
    declaredCatalogs: catalog.declaredCatalogs.map((declared) => ({ ...declared, envId: canonicalEnvId(set, declared.envId) })),
  };
}
