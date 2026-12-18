// Copyright (c) 2025 Reliant Labs

/**
 * Settings → Integrations: the products that use another integration's
 * connection, under that connection ("Uses your Google connection": Google
 * Drive, Docs, Slides, Tasks, Chat, Workspace Search). A product has no connection of its own, so its row
 * says where it stands against the caller's Google connection
 * (lib/integrationProducts.ts) and offers the one fix that state needs:
 *
 *   Connect Google        no Google connection yet;
 *   Allow access          connected, but not granted the product's scopes;
 *   Sign in again         the Google connection must be signed in to again;
 *   (nothing)             connected and granted, or not available here.
 *
 * Each fix is StartOAuth with the PRODUCT's id. The server routes it to
 * Google, asks for the product's scopes on top of what is granted, and widens
 * the default Google connection in place (incremental consent), so there is
 * never a second Google connection to manage and nothing to fill in: no
 * dialog, the flow starts from the row. On the web the page goes to Google and
 * comes back here; on the desktop the row waits for the system browser.
 */

import { useEffect, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { ExternalLink } from "lucide-react";
import { toast } from "sonner";

import { connectionErrorMessage, invalidateConnectionQueries, type Connection, type Integration } from "@/hooks/connection-queries";
import { ConnectionOAuthCancelled, connectWithOAuth, connectsThroughSystemBrowser } from "@/lib/connection-oauth";
import { ownerConnection, ownerConnectable, productAccess, type ProductAccess, type ProductGroup } from "@/lib/integrationProducts";
import { settingsPath } from "@/lib/paths";
import Button from "../forge-ui/button";
import Card from "../forge-ui/card";
import { IntegrationLogoTile } from "../icons/IntegrationLogo";
import { unavailableMethodMessage } from "../workflow/connections/ConnectIntegrationDialog";
import { WorkflowBadge } from "../workflows/WorkflowSourceBadge";

/**
 * Where to withdraw a grant at the provider, for an owner whose connections
 * Reliant only forgets on removal: revoking the token of Google's shared
 * client may remove the person's whole grant, gmail's and sheets' included.
 */
const PROVIDER_PERMISSIONS_URL: Record<string, string> = {
  google: "https://myaccount.google.com/permissions",
};

const BADGE: Partial<Record<ProductAccess, { label: string; variant: "neutral" | "warning" }>> = {
  enabled: { label: "Enabled", variant: "neutral" },
  needs_access: { label: "Needs access", variant: "warning" },
  reauth: { label: "Needs sign-in again", variant: "warning" },
};

export function IntegrationProducts({
  group,
  connections,
  showHeading = false,
}: {
  group: ProductGroup;
  /** Every connection the caller has; the owner's default is picked from them. */
  connections: readonly Connection[];
  /** Head the section with the owner's name: it has no connection group of its own above. */
  showHeading?: boolean;
}) {
  const { owner, products } = group;
  const connection = ownerConnection(connections, owner.id);
  const permissionsUrl = PROVIDER_PERMISSIONS_URL[owner.id];
  const account = connection?.accountLabel ? ` (${connection.accountLabel})` : "";

  return (
    <section aria-label={`${owner.displayName} products`} className="space-y-2" data-testid={`products-${owner.id}`}>
      {showHeading && <h2 className="text-sm font-semibold text-foreground">{owner.displayName}</h2>}
      {/* Said once for the group; each row says only what its own state needs. */}
      <p className="text-xs text-muted-foreground" data-testid={`products-${owner.id}-uses`}>
        Uses your {owner.displayName} connection{account}
      </p>
      <Card padding="none">
        <ul className="divide-y divide-border-subtle" aria-label={`Products that use your ${owner.displayName} connection`}>
          {products.map((product) => (
            <ProductRow key={product.id} product={product} owner={owner} connection={connection} />
          ))}
        </ul>
      </Card>
      {connection && permissionsUrl && (
        <p className="text-xs text-muted-foreground">
          Removing your {owner.displayName} connection makes Reliant forget it. To take back the access you gave, use{" "}
          <a href={permissionsUrl} target="_blank" rel="noreferrer" className="text-primary-ink underline-offset-2 hover:underline">
            your {owner.displayName} account&apos;s permissions
          </a>
          .
        </p>
      )}
    </section>
  );
}

function ProductRow({ product, owner, connection }: { product: Integration; owner: Integration; connection: Connection | undefined }) {
  const access = productAccess(product, owner, connection);
  const badge = BADGE[access];
  const [pending, setPending] = useState(false);
  const queryClient = useQueryClient();
  const inSystemBrowser = connectsThroughSystemBrowser();
  // A desktop flow waits on a loopback receiver; leaving the page releases it.
  const flow = useRef<AbortController | null>(null);
  useEffect(() => () => flow.current?.abort(), []);

  const start = async () => {
    const controller = new AbortController();
    flow.current = controller;
    setPending(true);
    try {
      const outcome = await connectWithOAuth({ integrationId: product.id, redirectAfter: settingsPath("integrations") }, controller.signal);
      if (outcome.kind === "connected") {
        invalidateConnectionQueries(queryClient);
        toast.success(`${product.displayName} can use your ${owner.displayName} connection`);
        setPending(false);
      }
    } catch (err) {
      if (err instanceof ConnectionOAuthCancelled) return;
      setPending(false);
      toast.error(`Could not connect ${product.displayName}`, { description: connectionErrorMessage(err) });
    } finally {
      if (flow.current === controller) flow.current = null;
    }
  };

  const cancel = () => {
    flow.current?.abort();
    flow.current = null;
    setPending(false);
  };

  // The group's caption already says which connection; the badge says Enabled.
  const detail: Record<ProductAccess, string | null> = {
    enabled: null,
    needs_access: `Your ${owner.displayName} connection hasn't been given ${product.displayName} access yet.`,
    reauth: `Sign in to ${owner.displayName} again to keep using ${product.displayName}.`,
    connect: `Connect ${owner.displayName} to use ${product.displayName}.`,
    unavailable: unavailableMethodMessage("oauth2", owner.displayName),
  };
  const action: Partial<Record<ProductAccess, { label: string; ariaLabel: string }>> = {
    connect: { label: `Connect ${owner.displayName}`, ariaLabel: `Connect ${owner.displayName} for ${product.displayName}` },
    needs_access: { label: "Allow access", ariaLabel: `Allow access for ${product.displayName}` },
    reauth: { label: "Sign in again", ariaLabel: `Sign in again for ${product.displayName}` },
  };
  const fix = ownerConnectable(owner) ? action[access] : undefined;

  return (
    <li className="flex flex-wrap items-center gap-x-4 gap-y-2 px-4 py-3" data-testid={`product-${product.id}`} data-access={access}>
      <IntegrationLogoTile icon={product.id} size="sm" />
      <div className="min-w-0 flex-[1_1_14rem]">
        <div className="flex min-w-0 flex-wrap items-center gap-2">
          <span className="truncate text-sm font-medium text-foreground">{product.displayName}</span>
          {badge && <WorkflowBadge label={badge.label} variant={badge.variant} />}
        </div>
        {detail[access] && <p className="mt-0.5 text-xs text-muted-foreground">{detail[access]}</p>}
        {pending && inSystemBrowser && (
          <p role="status" className="mt-0.5 text-xs text-muted-foreground">
            Finish signing in to {owner.displayName} in your browser. This will update when you&apos;re done.
          </p>
        )}
      </div>
      {fix && (
        <div className="flex shrink-0 items-center gap-1.5">
          {pending && inSystemBrowser && (
            <Button variant="ghost" size="sm" onClick={cancel}>
              Cancel
            </Button>
          )}
          {/* The icon goes in Button's rightIcon slot, not its label: the label
              is a `truncate` span, where an svg (display: block) drops to a
              second line and spills out of the fixed-height button. */}
          <Button
            variant="outline"
            size="sm"
            onClick={() => void start()}
            disabled={pending}
            aria-label={fix.ariaLabel}
            rightIcon={<ExternalLink />}
          >
            {pending ? (inSystemBrowser ? "Waiting for browser…" : "Opening…") : fix.label}
          </Button>
        </div>
      )}
    </li>
  );
}
