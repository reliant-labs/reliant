// Copyright (c) 2025 Reliant Labs

/**
 * Products that connect through another integration's connection: Google
 * Drive, Docs, Slides, Tasks, Chat and Workspace Search have no connections of
 * their own, they use the one Google connection and need their scopes on its
 * grant
 * (ConnectionService.ListIntegrations `connects_through` / `required_scopes`;
 * dev-docs/design/integration-mcp-backend.md §6.2).
 *
 * Whether a product can be used is computed here, from the scopes the owner's
 * connection was granted, with the same rule the server resolves a call by:
 * the caller's default connection to the owner, and every required scope in
 * its grant, compared exactly. Every action that fixes a missing piece is the
 * same call, StartOAuth with the PRODUCT's id: the server routes it to the
 * owner, asks for the owner's scopes plus the product's, and widens the
 * default connection in place when there is one.
 */

import type { Connection, Integration } from "../hooks/connection-queries";
import { methodsUnavailableHere } from "./integrationAvailability";

/**
 * Where one product stands for the caller:
 *   unavailable  the owner can't be connected on this deployment;
 *   connect      no connection to the owner yet;
 *   reauth       the owner's connection must be signed in to again;
 *   needs_access connected, but its grant lacks the product's scopes;
 *   enabled      connected and granted.
 */
export type ProductAccess = "unavailable" | "connect" | "reauth" | "needs_access" | "enabled";

/** One owner (Google) and the products that connect through it, by name. */
export interface ProductGroup {
  owner: Integration;
  products: Integration[];
}

/** Whether an integration is a product of another's connection. */
export function isProduct(integration: Integration): boolean {
  return !!integration.connectsThrough;
}

/** The products in a catalog, grouped by the listed owner they connect through. */
export function productGroups(integrations: readonly Integration[]): ProductGroup[] {
  const byOwner = new Map<string, Integration[]>();
  for (const integration of integrations) {
    if (!integration.connectsThrough) continue;
    byOwner.set(integration.connectsThrough, [...(byOwner.get(integration.connectsThrough) ?? []), integration]);
  }
  const groups: ProductGroup[] = [];
  for (const [ownerId, products] of byOwner) {
    const owner = integrations.find((integration) => integration.id === ownerId);
    // The server lists a product only beside its owner; without it there is
    // nothing to connect through.
    if (!owner) continue;
    groups.push({ owner, products: [...products].sort((a, b) => a.displayName.localeCompare(b.displayName)) });
  }
  return groups.sort((a, b) => a.owner.displayName.localeCompare(b.owner.displayName));
}

/**
 * The connection a product's calls resolve to: the caller's own default
 * connection to the owner, or, with no default, their first one.
 */
export function ownerConnection(connections: readonly Connection[], ownerId: string): Connection | undefined {
  const mine = connections.filter((connection) => connection.ownerKind === "user" && connection.integrationId === ownerId);
  return mine.find((connection) => connection.isDefault) ?? mine[0];
}

/** The product's required scopes its owner's connection was not granted. */
export function missingScopes(product: Integration, connection: Connection | undefined): string[] {
  const granted = new Set(connection?.scopes ?? []);
  return (product.requiredScopes ?? []).filter((scope) => !granted.has(scope));
}

/** Whether the owner can be signed in to here: what every fix for a product needs. */
export function ownerConnectable(owner: Integration): boolean {
  return owner.methods.some((method) => method.kind !== "none") && !methodsUnavailableHere(owner.methods);
}

export function productAccess(product: Integration, owner: Integration, connection: Connection | undefined): ProductAccess {
  if (!connection) return ownerConnectable(owner) ? "connect" : "unavailable";
  if (connection.status !== "active") return "reauth";
  return missingScopes(product, connection).length > 0 ? "needs_access" : "enabled";
}
