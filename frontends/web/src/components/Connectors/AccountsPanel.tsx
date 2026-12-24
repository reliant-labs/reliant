// Copyright (c) 2026 Reliant Labs

/**
 * An opened connector's accounts: each with what it acts as, who it is for,
 * what names it and when it was last used, and the ConnectionService's own
 * writes (Test, Rename, Make default, Remove behind a confirmation that names
 * the automations losing it). Nothing here ever reads a secret.
 *
 * An organization's accounts are read-only to its members; its admins manage
 * them, each write made as the org's (owner_org_id). A key that can reach any
 * host is pinned to hosts: its row lists them and its id, and "Duplicate with
 * new hosts" makes another.
 */

import { useRef, useState } from "react";
import { Plus } from "lucide-react";
import { toast } from "sonner";

import {
  connectionErrorMessage,
  useDeleteConnection,
  useRenameConnection,
  useSetDefaultConnection,
  useTestConnection,
  type Connection,
  type Integration,
} from "@/hooks/connection-queries";
import type { Trigger } from "@/hooks/trigger-model";
import { UNPINNED_REFUSED_FROM, unpinnedNotice } from "@/lib/allowedHosts";
import { automationsByConnection, isUnpinned, providerName, reauthSentence, testFailureSentence, usedBySentence, type LinkedAccount } from "@/lib/connectors";
import { methodsUnavailableHere } from "@/lib/integrationAvailability";
import { settingsPath } from "@/lib/paths";
import { formatAbsoluteTime, formatRelativeTime } from "@/lib/relativeTime";

import Button from "../forge-ui/button";
import ConfirmationDialog from "../forge-ui/confirmation_dialog";
import { RowMenu } from "../workflows/RowMenu";
import { WorkflowBadge } from "../workflows/WorkflowSourceBadge";
import { PanelHeading, STATUS_BADGE } from "./connectorBits";
import { SignInAgain } from "./SignInAgain";
import type { ConnectAccount, OwnerOrg } from "./useConnectAccount";

/** The integrations whose events can start a workflow (their manifests declare triggers). */
const STARTS_WORKFLOWS = new Set(["github", "gmail", "linear", "reliant_cloud", "sentry", "slack", "twilio"]);

export function AccountsPanel({
  integrationId,
  name,
  integration,
  connections,
  linked,
  installUrl,
  triggers,
  org,
  account,
}: {
  integrationId: string;
  name: string;
  integration?: Integration;
  connections: readonly Connection[];
  /** The account linked to the person's Reliant account, managed in Settings. */
  linked?: LinkedAccount;
  installUrl?: string;
  triggers: readonly Trigger[];
  org?: OwnerOrg;
  account: ConnectAccount;
}) {
  const used = automationsByConnection(triggers);
  const connectable = !!integration && integration.methods.some((method) => method.kind !== "none") && !methodsUnavailableHere(integration.methods);
  const hasOrg = connections.some((connection) => connection.ownerKind === "org");
  const provider = providerName(integrationId, name);
  return (
    <section className="space-y-3">
      <PanelHeading title="Accounts" needsMachine={false}>
        Reliant connects to {provider} for you, so it works with no machine on
        {STARTS_WORKFLOWS.has(integrationId) ? " and can start workflows." : "."}
      </PanelHeading>
      <ul className="divide-y divide-border-subtle rounded-lg border border-border bg-background" aria-label={`${name} accounts`}>
        {linked && (
          <LinkedAccountRow
            linked={linked}
            name={name}
            installUrl={installUrl}
            savedDefault={connections.some((connection) => connection.ownerKind === "user" && connection.isDefault)}
          />
        )}
        {connections.map((connection) => (
          <AccountRow
            key={connection.id}
            connection={connection}
            integrationName={name}
            integration={integration}
            automations={used.get(connection.id) ?? []}
            org={org}
            onDuplicate={
              integration && !(connection.ownerKind === "org" && account.orgDisabled)
                ? () => account.duplicate(integration, connection)
                : undefined
            }
          />
        ))}
      </ul>
      {hasOrg && org && !org.canAdminister && (
        <p className="text-meta text-muted-foreground">
          {org.name}’s accounts work in {org.name}’s automations. Only its admins and owners add and manage them.
        </p>
      )}
      {connectable && (
        <Button
          variant="outline"
          size="sm"
          leftIcon={<Plus />}
          onClick={() => account.connect(integration, { another: !!linked })}
          aria-label={`Add another ${name} account`}
          className="max-sm:w-full touch:min-h-11"
        >
          Add another account
        </Button>
      )}
    </section>
  );
}

/** Nothing to test, rename or remove here: it belongs to the Reliant account. */
function LinkedAccountRow({
  linked,
  name,
  installUrl,
  savedDefault,
}: {
  linked: LinkedAccount;
  name: string;
  installUrl?: string;
  /** A saved default account is used ahead of this one. */
  savedDefault: boolean;
}) {
  const status = linked.needsReconnect ? STATUS_BADGE.needs_reauth : linked.needsInstall ? STATUS_BADGE.needs_setup : null;
  return (
    <li className="flex flex-wrap items-start gap-x-4 gap-y-2 px-4 py-3" data-testid="linked-account">
      <div className="min-w-0 flex-[1_1_16rem]">
        <div className="flex min-w-0 flex-wrap items-center gap-2">
          <span className="min-w-0 break-words text-ui font-medium text-foreground">{linked.login ?? `Your ${name} account`}</span>
          {status && <WorkflowBadge label={status.label} variant={status.variant} />}
        </div>
        <p className="mt-0.5 text-meta text-muted-foreground">You, in all projects · Linked to your Reliant account</p>
        <p className="mt-0.5 text-meta text-muted-foreground">
          {savedDefault ? "Steps that name no account use your saved default ahead of this one." : `Steps that name only ${name} use it.`}
        </p>
        {linked.needsInstall && (
          <p className="mt-0.5 text-meta text-warning-ink">
            The Reliant GitHub App isn’t installed on any of your accounts, so it can’t reach your repositories.{" "}
            {installUrl && (
              <a href={installUrl} target="_blank" rel="noreferrer" className="font-medium text-primary-ink hover:underline">
                Install it on GitHub
              </a>
            )}
          </p>
        )}
      </div>
      <a href={settingsPath("git-connections")} className="inline-flex shrink-0 items-center text-ui font-medium text-primary-ink hover:underline touch:min-h-11">
        Manage in Settings → GitHub
      </a>
    </li>
  );
}

function AccountRow({
  connection,
  integrationName,
  integration,
  automations,
  org,
  onDuplicate,
}: {
  connection: Connection;
  integrationName: string;
  integration?: Integration;
  automations: Trigger[];
  org?: OwnerOrg;
  onDuplicate?: () => void;
}) {
  const isOrg = connection.ownerKind === "org";
  const canManage = !isOrg || !!org?.canAdminister;
  // An org's account is acted on as that org's, explicitly (owner_org_id).
  const ownerOrgId = isOrg ? connection.orgId : undefined;
  const orgName = org?.name ?? "your organization";
  const defaultOf = isOrg ? `${orgName}'s default` : "your default";
  // A key pinned to hosts is used only by what is granted it, never as the
  // integration's default: nothing here offers or describes it as one.
  const grantsOnly = connection.accessMode === "grants";
  const isDefault = connection.isDefault && !grantsOnly;
  const [renaming, setRenaming] = useState(false);
  const [draft, setDraft] = useState(connection.name);
  const [removing, setRemoving] = useState(false);
  const rename = useRenameConnection();
  const makeDefault = useSetDefaultConnection();
  const test = useTestConnection();
  const remove = useDeleteConnection();
  const label = connection.name || connection.accountLabel || integrationName;
  const provider = providerName(connection.integrationId, integrationName);
  const hosts = connection.allowedHosts ?? [];
  const unpinned = isUnpinned(connection, integration);
  const duplicable = !!integration?.requiresAllowedHosts && !!onDuplicate && (hosts.length > 0 || unpinned);
  const needsReauth = connection.status === "needs_reauth";
  const status = needsReauth ? STATUS_BADGE.needs_reauth : connection.status === "revoked" ? STATUS_BADGE.revoked : connection.status === "unknown" ? STATUS_BADGE.unknown : null;
  const rowRef = useRef<HTMLLIElement>(null);
  /** Focus returns to the row's menu after a rename or a dismissed confirmation. */
  const focusMenu = () => requestAnimationFrame(() => rowRef.current?.querySelector<HTMLElement>('[aria-haspopup="menu"]')?.focus());

  const stopRenaming = () => {
    setRenaming(false);
    focusMenu();
  };

  const saveName = () => {
    const name = draft.trim();
    if (!name || name === connection.name) {
      stopRenaming();
      return;
    }
    rename.mutate(
      { id: connection.id, name, ownerOrgId },
      {
        onSuccess: () => {
          stopRenaming();
          toast.success(`Renamed to “${name}”`);
        },
        onError: (error) => toast.error("Could not rename the account", { description: connectionErrorMessage(error) }),
      },
    );
  };

  const copyId = () =>
    void navigator.clipboard.writeText(connection.id).then(
      () => toast.success("Account id copied"),
      () => toast.error("Could not copy the account id", { description: connection.id }),
    );

  const runTest = () =>
    test.mutate(
      { id: connection.id, ownerOrgId },
      {
        onSuccess: (result) => {
          if (result.ok) {
            toast.success(result.probed ? `${label} works${result.accountLabel ? `: signed in as ${result.accountLabel}` : ""}` : `${label} is saved; ${integrationName} has no way to check it`);
          } else {
            toast.error(`${label} did not work`, { description: testFailureSentence(result.errorClass, provider) });
          }
        },
        onError: (error) => toast.error("Could not test the account", { description: connectionErrorMessage(error) }),
      },
    );

  const removeDescription = [
    automations.length > 0
      ? `${automations.length === 1 ? "1 automation names it" : `${automations.length} automations name it`} (${automations
          .slice(0, 3)
          .map((a) => a.name)
          .join(", ")}${automations.length > 3 ? ", …" : ""}) and will stop working until it gets another account.`
      : "No automation names it.",
    isDefault ? `Steps that use ${defaultOf} ${integrationName} account will have none until you pick another.` : "",
    `Reliant revokes it at ${provider} where it can, and forgets the credential.`,
  ]
    .filter(Boolean)
    .join(" ");

  return (
    <li ref={rowRef} className="flex flex-wrap items-start gap-x-4 gap-y-2 px-4 py-3" data-testid={`connection-${connection.id}`}>
      <div className="min-w-0 flex-[1_1_16rem]">
        {renaming ? (
          <form
            className="flex flex-wrap items-center gap-2"
            onSubmit={(event) => {
              event.preventDefault();
              saveName();
            }}
          >
            <label htmlFor={`rename-${connection.id}`} className="sr-only">
              Name
            </label>
            <input
              id={`rename-${connection.id}`}
              autoFocus
              value={draft}
              onChange={(event) => setDraft(event.target.value)}
              onKeyDown={(event) => {
                if (event.key === "Escape") {
                  event.preventDefault();
                  setDraft(connection.name);
                  stopRenaming();
                }
              }}
              className="h-8 min-w-0 flex-1 rounded-md border border-border bg-background px-2 text-ui text-foreground focus:outline-none focus-visible:ring-2 focus-visible:ring-ring touch:h-11"
            />
            <Button type="submit" size="sm" disabled={rename.isPending}>
              Save
            </Button>
            <Button
              type="button"
              variant="ghost"
              size="sm"
              onClick={() => {
                setDraft(connection.name);
                stopRenaming();
              }}
            >
              Cancel
            </Button>
          </form>
        ) : (
          <div className="flex min-w-0 flex-wrap items-center gap-2">
            <span className="min-w-0 break-words text-ui font-medium text-foreground">{label}</span>
            {isDefault && <WorkflowBadge label="Default" variant="info" />}
            {status && <WorkflowBadge label={status.label} variant={status.variant} />}
            {unpinned && <WorkflowBadge label="Unpinned" variant="warning" testId={`connection-unpinned-${connection.id}`} />}
          </div>
        )}
        <p className="mt-0.5 text-meta text-muted-foreground">
          {[
            isOrg ? `Everyone at ${orgName}` : "You, in all projects",
            connection.accountLabel && connection.accountLabel !== label ? `Acts as ${connection.accountLabel}` : "",
            usedBySentence(automations) || "No automation names it",
            connection.lastUsedAt ? `Last used ${formatRelativeTime(connection.lastUsedAt)}` : "Not used yet",
          ]
            .filter(Boolean)
            .join(" · ")}
          {connection.lastUsedAt && <span className="sr-only"> ({formatAbsoluteTime(connection.lastUsedAt)})</span>}
        </p>
        {needsReauth && <p className="mt-0.5 text-meta text-warning-ink">{reauthSentence(connection.statusReason, provider)}</p>}
        {isDefault && <p className="mt-0.5 text-meta text-muted-foreground">Steps that name only {integrationName} use it.</p>}
        {grantsOnly && <p className="mt-0.5 text-meta text-muted-foreground">Only workflows granted it can use it.</p>}
        {hosts.length > 0 && (
          <p className="mt-0.5 text-meta text-muted-foreground" data-testid={`connection-hosts-${connection.id}`}>
            Only sent to{" "}
            {hosts.map((host, i) => (
              <span key={host}>
                {i > 0 && ", "}
                <code className="break-all font-mono text-foreground">{host}</code>
              </span>
            ))}
          </p>
        )}
        {hosts.length > 0 && (
          <p className="mt-0.5 break-all font-mono text-meta text-muted-foreground" data-testid={`connection-id-${connection.id}`}>
            id {connection.id}
          </p>
        )}
        {unpinned && (
          <p className="mt-0.5 text-meta text-warning-ink">
            {unpinnedNotice(UNPINNED_REFUSED_FROM)}
            {canManage && duplicable ? " Use “Duplicate with new hosts”." : ""}
          </p>
        )}
      </div>
      {!renaming && (
        <div className="flex shrink-0 items-center gap-1.5">
          {canManage && needsReauth && connection.authKind === "oauth2" && (
            <SignInAgain connection={connection} provider={provider} ariaLabel={`Sign in again to ${label}`} />
          )}
          {canManage && (
            <Button variant="outline" size="sm" onClick={runTest} disabled={test.isPending} aria-label={`Test ${label}`} className="touch:min-h-11">
              {test.isPending ? "Testing…" : "Test"}
            </Button>
          )}
          <RowMenu
            label={`More actions for ${label}`}
            actions={
              // A member can't change an org's account, but may still name it in a workflow.
              !canManage
                ? [{ label: "Copy id", onSelect: copyId }]
                : [
                    { label: "Rename", onSelect: () => setRenaming(true) },
                    ...(connection.isDefault || grantsOnly
                      ? []
                      : [
                          {
                            label: "Make default",
                            onSelect: () =>
                              makeDefault.mutate(
                                { id: connection.id, ownerOrgId },
                                {
                                  onSuccess: () => toast.success(`${label} is now ${defaultOf} ${integrationName} account`),
                                  onError: (error) => toast.error("Could not change the default", { description: connectionErrorMessage(error) }),
                                },
                              ),
                          },
                        ]),
                    { label: "Copy id", onSelect: copyId },
                    ...(duplicable && onDuplicate ? [{ label: "Duplicate with new hosts", onSelect: onDuplicate }] : []),
                    { label: "Remove…", destructive: true, onSelect: () => setRemoving(true) },
                  ]
            }
          />
        </div>
      )}
      <ConfirmationDialog
        open={removing}
        title={`Remove ${label}?`}
        description={removeDescription}
        confirmLabel="Remove account"
        loading={remove.isPending}
        onCancel={() => {
          setRemoving(false);
          focusMenu();
        }}
        onConfirm={() =>
          remove.mutate(
            { id: connection.id, ownerOrgId },
            {
              onSuccess: () => {
                setRemoving(false);
                toast.success(`Removed ${label}`);
              },
              onError: (error) => {
                setRemoving(false);
                focusMenu();
                toast.error("Could not remove the account", { description: connectionErrorMessage(error) });
              },
            },
          )
        }
      />
    </li>
  );
}
