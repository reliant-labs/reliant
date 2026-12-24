// Copyright (c) 2026 Reliant Labs

/**
 * Adding an account. An organization's admin is asked first who it is for;
 * then the same connect dialog the workflow builder uses (sign in at the
 * provider, or paste a key).
 *
 * "Everyone at <org>" is offered only to its owners and admins, and only until
 * the server says this deployment has not enabled org connections
 * (ORG_CONNECTIONS_DISABLED): there is no read for that, so it is learned
 * from the refusal.
 */

import { useId, useState, type ReactNode } from "react";

import type { Connection, Integration } from "@/hooks/connection-queries";
import { connectorsPath } from "@/lib/paths";

import Button from "../forge-ui/button";
import Modal from "../forge-ui/modal";
import { IntegrationIcon } from "../workflow/palette/IntegrationIcon";
import { ConnectIntegrationDialog, type ConnectIntegrationTarget } from "../workflow/connections/ConnectIntegrationDialog";

export interface OwnerOrg {
  id: string;
  name: string;
  canAdminister: boolean;
}

/**
 * `saved`: the account must be a connection of its own (an org's, or one more
 * beside the linked account), which the delegated method never makes. It is
 * left out where there is another way to connect.
 */
function connectTargetOf(integration: Integration, saved = false): ConnectIntegrationTarget {
  const stored = integration.methods.filter((method) => method.kind !== "delegated");
  const methods = saved && stored.some((method) => method.kind !== "none" && method.available) ? stored : integration.methods;
  return {
    integrationId: integration.id,
    displayName: integration.displayName,
    icon: integration.id,
    connection: { methods, params: integration.params, requiresAllowedHosts: integration.requiresAllowedHosts ?? false },
  };
}

/** Whether there is anything an organization could save: a method that is not the person's own linked account. */
function canBeShared(integration: Integration): boolean {
  return integration.methods.some((method) => method.available && method.kind !== "delegated" && method.kind !== "none");
}

export interface ConnectAccount {
  /**
   * Add an account to `integration`, asking who it is for where that is a
   * choice. `another` is one more beside the linked account.
   */
  connect: (integration: Integration, options?: { another?: boolean }) => void;
  /** "Duplicate with new hosts": a new account named like `connection`, for the same owner. */
  duplicate: (integration: Integration, connection: Connection) => void;
  /** The deployment refused an org connection: say so, and stop offering it. */
  orgDisabled: boolean;
  dialogs: ReactNode;
}

export function useConnectAccount(org: OwnerOrg | undefined): ConnectAccount {
  const [asking, setAsking] = useState<{ integration: Integration; another: boolean } | null>(null);
  const [target, setTarget] = useState<{ target: ConnectIntegrationTarget; forOrg: boolean } | null>(null);
  const [orgDisabled, setOrgDisabled] = useState(false);
  const canShare = !!org?.canAdminister && !orgDisabled;

  const open = (next: ConnectIntegrationTarget, forOrg: boolean) => {
    setAsking(null);
    setTarget({ target: next, forOrg });
  };

  return {
    connect: (integration, options) => {
      const another = !!options?.another;
      if (canShare && canBeShared(integration)) setAsking({ integration, another });
      else open(connectTargetOf(integration, another), false);
    },
    duplicate: (integration, connection) =>
      open(
        { ...connectTargetOf(integration, true), duplicateOf: { name: connection.name || integration.displayName } },
        connection.ownerKind === "org",
      ),
    orgDisabled,
    dialogs: (
      <>
        {asking && org && (
          <WhoCanUseIt
            integration={asking.integration}
            orgName={org.name}
            onCancel={() => setAsking(null)}
            onContinue={(forOrg) => open(connectTargetOf(asking.integration, forOrg || asking.another), forOrg)}
          />
        )}
        <ConnectIntegrationDialog
          target={target?.target ?? null}
          onClose={() => setTarget(null)}
          redirectAfter={connectorsPath()}
          owner={target?.forOrg && org ? { orgId: org.id, orgName: org.name } : undefined}
          onOrgConnectionsDisabled={() => setOrgDisabled(true)}
        />
      </>
    ),
  };
}

function WhoCanUseIt({
  integration,
  orgName,
  onCancel,
  onContinue,
}: {
  integration: Integration;
  orgName: string;
  onCancel: () => void;
  onContinue: (forOrg: boolean) => void;
}) {
  const [forOrg, setForOrg] = useState(false);
  const name = useId();
  const options = [
    { value: false, label: "Just you", hint: "In all your projects." },
    { value: true, label: `Everyone at ${orgName}`, hint: `In ${orgName}’s automations. Only admins see this choice.` },
  ];
  return (
    <Modal
      open
      onClose={onCancel}
      size="sm"
      title={
        <span className="flex items-center gap-3 whitespace-normal">
          <IntegrationIcon hint={integration.id} />
          <span className="min-w-0">Connect {integration.displayName}</span>
        </span>
      }
    >
      <form
        onSubmit={(event) => {
          event.preventDefault();
          onContinue(forOrg);
        }}
        className="space-y-4"
      >
        <fieldset>
          <legend className="mb-2 text-ui font-semibold text-foreground">Who can use it?</legend>
          <div className="divide-y divide-border-subtle rounded-lg border border-border">
            {options.map((option) => (
              <label key={option.label} className="flex cursor-pointer items-start gap-3 px-3 py-2.5 touch:min-h-11">
                <input
                  type="radio"
                  name={name}
                  checked={forOrg === option.value}
                  onChange={() => setForOrg(option.value)}
                  className="mt-1 size-4 accent-primary"
                />
                <span className="min-w-0">
                  <span className="block text-ui text-foreground">{option.label}</span>
                  <span className="block text-meta text-muted-foreground">{option.hint}</span>
                </span>
              </label>
            ))}
          </div>
        </fieldset>
        <div className="flex justify-end gap-2">
          <Button type="button" variant="ghost" size="sm" onClick={onCancel}>
            Cancel
          </Button>
          <Button type="submit" variant="primary" size="sm">
            Continue
          </Button>
        </div>
      </form>
    </Modal>
  );
}
