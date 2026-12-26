// Copyright (c) 2025 Reliant Labs

/**
 * The domain queries' keys, apart from the hooks (forge-domain-queries.ts): the
 * Setup Guide's store watches them from the app's entry chunk, which must not
 * pull in the domains data layer.
 */
export const domainKeys = {
  all: ["forge", "domains"] as const,
  /** One org's domains ("" for none named): a domain is an org resource. */
  list: (orgId: string | null) => [...domainKeys.all, "list", orgId ?? ""] as const,
};
