// Copyright (c) 2025 Reliant Labs

/**
 * "Connect GitHub…": make a connection to an integration without leaving the
 * builder. Offers the integration's methods most-preferred first:
 *
 *   - oauth2      sign in at the provider (lib/connection-oauth.ts). On the
 *                 web the page goes to the provider and comes back to the
 *                 builder with `?connection=<id>`; on the desktop consent
 *                 runs in the system browser while this dialog waits, then
 *                 hands back the connection.
 *   - api_key /   paste the credential (write-only: it is sealed server-side
 *     basic       and never comes back). An api_key Reliant can mint itself
 *                 (`reliantMints`: Reliant Cloud's access token) is one
 *                 click instead, with pasting a token kept as the fallback.
 *   - delegated   nothing to connect: the deployment provides it. Hosted
 *                 GitHub says which GitHub account (linked to the Reliant
 *                 account) runs use, or links one when there is none.
 *
 * An unavailable method is listed in plain words, never hidden, and when no
 * method is available the dialog says the integration can't be connected
 * here instead of offering a dead Connect. The precise reason (which env vars
 * are unset) is for whoever runs the deployment: it is in the server log, and
 * shown here only on a dev deployment.
 *
 * An integration that can reach any host (generic HTTP, `requiresAllowedHosts`)
 * also asks for the hosts the key may be sent to, fixed at creation, and which
 * header carries it. Such a key is usable only by what is granted it, so the
 * dialog ends on a note saying so instead of closing, with the optional
 * agent-chat grant (SetAttendedAgentAccess) made right after the create.
 * "Duplicate with new hosts" opens it with the old connection's name filled
 * in: the key is pasted again, because it is never read back.
 */

import { useEffect, useRef, useState, type ClipboardEvent, type FormEvent, type KeyboardEvent } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";
import { ExternalLink, KeyRound, Loader2, X } from "lucide-react";

import Modal from "../../forge-ui/modal";
import Button from "@/components/forge-ui/button";
import { CardInset } from "../../forge-ui/card";
import ToggleSwitch from "../../forge-ui/toggle_switch";
import {
  apiKeyConnectionRequest,
  connectionErrorMessage,
  createdConnection,
  invalidateConnectionQueries,
  isOrgConnectionsDisabled,
  useCreateApiKeyConnection,
  useCreateReliantTokenConnection,
  useIntegrations,
  useSetAttendedAgentAccess,
  type AuthMethod,
  type Connection,
  type ConnectionParam,
} from "../../../hooks/connection-queries";
import { useCatalogEntry } from "../../../hooks/catalog-queries";
import { MAX_ALLOWED_HOSTS, normalizeHostEntry, splitHostEntries } from "../../../lib/allowedHosts";
import { ConnectionOAuthCancelled, connectWithOAuth, connectsThroughSystemBrowser } from "../../../lib/connection-oauth";
import { cn } from "../../../lib/utils";
import { IntegrationIcon } from "../palette/IntegrationIcon";
import { getIsDev } from "../../../lib/constants";
import { useGitHubCredential } from "@/hooks/useGitHubCredential";
import { connectGitHub } from "@/lib/github-connect";
import { settingsPath } from "@/lib/paths";

export interface ConnectIntegrationTarget {
  /** Any catalog ref of the integration; its entry carries the connection methods. Omit when `connection` is given. */
  ref?: string;
  /**
   * The methods and params already in hand (ConnectionService.ListIntegrations), so no catalog entry is fetched.
   * `requiresAllowedHosts` comes from the same list; when it is absent the dialog looks it up there.
   */
  connection?: { methods: AuthMethod[]; params: ConnectionParam[]; requiresAllowedHosts?: boolean };
  integrationId: string;
  displayName: string;
  icon?: string;
  /** "Duplicate with new hosts": the connection being replaced, whose name is filled in. Its key is never fetched. */
  duplicateOf?: { name: string };
}

/**
 * The headers a key for an integration that leaves placement open may use
 * (CreateApiKeyConnection `fields.header`; the server's allow-list).
 */
export const API_KEY_HEADERS: ReadonlyArray<{ value: string; label: string }> = [
  { value: "bearer", label: "Authorization: Bearer <key>" },
  { value: "x-api-key", label: "X-API-Key: <key>" },
  { value: "api-key", label: "Api-Key: <key>" },
  { value: "x-auth-token", label: "X-Auth-Token: <key>" },
];

export interface ConnectIntegrationDialogProps {
  target: ConnectIntegrationTarget | null;
  onClose: () => void;
  onConnected?: (connection: Connection) => void;
  /** Where OAuth lands afterwards; defaults to the current page. */
  redirectAfter?: string;
  /** Connect it for this organization (its admins only), named in the title. */
  owner?: { orgId: string; orgName: string };
  /** The deployment refused because it has not enabled org connections. */
  onOrgConnectionsDisabled?: () => void;
}

const METHOD_LABEL: Record<AuthMethod["kind"], string> = {
  oauth2: "Sign in",
  api_key: "API key",
  basic: "Username and password",
  delegated: "Provided by Reliant",
  none: "No credential",
  unknown: "Other",
};

/** What an end user is told about a method this deployment hasn't set up. */
export function unavailableMethodMessage(kind: AuthMethod["kind"], displayName: string): string {
  switch (kind) {
    case "oauth2":
      return `${displayName} sign-in isn't available on this deployment yet.`;
    case "api_key":
      return "Connecting with an API key isn't available on this deployment yet.";
    case "basic":
      return "Connecting with a username and password isn't available on this deployment yet.";
    case "delegated":
      return `Connecting ${displayName} through your Reliant account isn't available on this deployment yet.`;
    default:
      return "This way of connecting isn't available on this deployment yet.";
  }
}

function currentPath(): string {
  if (typeof window === "undefined") return "/";
  return `${window.location.pathname}${window.location.search}`;
}

export function ConnectIntegrationDialog({ target, onClose, onConnected, redirectAfter, owner, onOrgConnectionsDisabled }: ConnectIntegrationDialogProps) {
  if (!target) return null;
  return (
    <ConnectBody
      target={target}
      onClose={onClose}
      onConnected={onConnected}
      redirectAfter={redirectAfter}
      owner={owner}
      onOrgConnectionsDisabled={onOrgConnectionsDisabled}
    />
  );
}

function ConnectBody({
  target,
  onClose,
  onConnected,
  redirectAfter,
  owner,
  onOrgConnectionsDisabled,
}: Omit<ConnectIntegrationDialogProps, "target"> & { target: ConnectIntegrationTarget }) {
  const entryQuery = useCatalogEntry(target.connection ? undefined : target.ref);
  const connectionInfo = target.connection ?? entryQuery.data?.connection;
  const methods = (connectionInfo?.methods ?? []).filter((m) => m.kind !== "none");
  const params = connectionInfo?.params ?? [];
  const [chosen, setChosen] = useState<AuthMethod["kind"] | null>(null);
  const active = methods.find((m) => m.kind === chosen) ?? methods.find((m) => m.available);
  // A catalog entry (the builder's path) doesn't carry the flag: ListIntegrations does.
  const integrations = useIntegrations();
  const requiresHosts =
    target.connection?.requiresAllowedHosts ??
    integrations.data?.find((integration) => integration.id === target.integrationId)?.requiresAllowedHosts ??
    false;
  const pinned = requiresHosts && active !== undefined && (active.kind === "api_key" || active.kind === "basic");
  // A key whose integration leaves its placement open (generic HTTP) lists a
  // "header" field: one of a fixed set, so it is a picker, never free text.
  const offersHeader = active?.kind === "api_key" && "header" in active.fieldLabels;
  const [name, setName] = useState(target.duplicateOf ? `${target.duplicateOf.name} (new hosts)` : "");
  const [fields, setFields] = useState<Record<string, string>>({});
  const [paramValues, setParamValues] = useState<Record<string, string>>({});
  const [hosts, setHosts] = useState<string[]>([]);
  const [hostDraft, setHostDraft] = useState("");
  const [hostError, setHostError] = useState<string | null>(null);
  // What the last add or remove did, for a screen reader (a polite live region).
  const [hostNews, setHostNews] = useState("");
  const [header, setHeader] = useState("bearer");
  const [agentChats, setAgentChats] = useState(false);
  // agentChats: "on", "off", or why turning agent chats on failed.
  const [created, setCreated] = useState<{ connection: Connection; agentChats: string } | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [redirecting, setRedirecting] = useState(false);
  const createKey = useCreateApiKeyConnection();
  const mintKey = useCreateReliantTokenConnection();
  // An api_key Reliant can mint is offered as one click; pasting a token of
  // one's own stays available behind this switch.
  const [pasteKey, setPasteKey] = useState(false);
  const setAttendedAgentAccess = useSetAttendedAgentAccess();
  const queryClient = useQueryClient();
  const inSystemBrowser = connectsThroughSystemBrowser();
  // A desktop flow waits on a loopback receiver; closing the dialog releases it.
  const pendingOAuth = useRef<AbortController | null>(null);
  useEffect(() => () => pendingOAuth.current?.abort(), []);

  const startOAuth = async () => {
    setError(null);
    setRedirecting(true);
    const controller = new AbortController();
    pendingOAuth.current = controller;
    try {
      const outcome = await connectWithOAuth(
        {
          integrationId: target.integrationId,
          name: name.trim() || undefined,
          redirectAfter: redirectAfter ?? currentPath(),
          params: paramValues,
          ownerOrgId: owner?.orgId,
        },
        controller.signal,
      );
      if (outcome.kind === "connected") {
        invalidateConnectionQueries(queryClient);
        onConnected?.(outcome.connection);
        onClose();
      }
    } catch (err) {
      if (err instanceof ConnectionOAuthCancelled) return;
      setRedirecting(false);
      if (isOrgConnectionsDisabled(err)) {
        onOrgConnectionsDisabled?.();
        setError(`Adding connections for ${owner?.orgName ?? "an organization"} isn't enabled on this deployment yet.`);
      } else {
        setError(connectionErrorMessage(err));
      }
    } finally {
      if (pendingOAuth.current === controller) pendingOAuth.current = null;
    }
  };

  const cancelOAuth = () => {
    pendingOAuth.current?.abort();
    pendingOAuth.current = null;
    setRedirecting(false);
  };

  /**
   * Adds typed or pasted entries as chips. Valid ones are added (normalized,
   * without duplicates, up to the limit). Every other entry stays in the
   * field to fix, except one that may be a key, which is cleared. The first
   * problem is reported against what is left in the field, never quoting it.
   */
  const addHosts = (text: string): string[] | null => {
    let next = [...hosts];
    const added: string[] = [];
    const kept: string[] = [];
    let problem: { reason: string; keptIndex: number | null } | null = null;
    for (const entry of splitHostEntries(text)) {
      const result = normalizeHostEntry(entry);
      if (!result.ok) {
        problem ??= { reason: result.reason, keptIndex: result.secret ? null : kept.length };
        if (!result.secret) kept.push(entry);
        continue;
      }
      if (next.includes(result.host)) continue;
      if (next.length >= MAX_ALLOWED_HOSTS) {
        problem ??= {
          reason: `at most ${MAX_ALLOWED_HOSTS} hosts; the rest are left in the field. Split the API's hosts across connections.`,
          keptIndex: null,
        };
        kept.push(entry);
        continue;
      }
      next = [...next, result.host];
      added.push(result.host);
    }
    setHosts(next);
    setHostDraft(kept.join(" "));
    setHostError(problem ? hostProblemMessage(problem, kept.length) : null);
    if (added.length > 0) setHostNews(`Added ${added.join(", ")}. ${next.length} of ${MAX_ALLOWED_HOSTS} hosts.`);
    return problem ? null : next;
  };

  const removeHost = (host: string) => {
    setHosts((prev) => prev.filter((h) => h !== host));
    setHostNews(`Removed ${host}.`);
  };

  const submitKey = async (event: FormEvent) => {
    event.preventDefault();
    if (!active) return;
    setError(null);
    let allowedHosts: string[] | undefined;
    if (pinned) {
      const added = hostDraft.trim() ? addHosts(hostDraft) : hosts;
      if (added === null) return;
      if (added.length === 0) {
        setHostError("Add at least one host the key may be sent to.");
        return;
      }
      allowedHosts = added;
    }
    try {
      const connection = createdConnection(
        await createKey.mutateAsync(
          apiKeyConnectionRequest({
            integrationId: target.integrationId,
            name: name.trim() || target.displayName,
            kind: active.kind === "basic" ? "basic" : "api_key",
            fields: offersHeader ? { ...fields, header } : fields,
            params: paramValues,
            ownerOrgId: owner?.orgId,
            allowedHosts,
          }),
        ),
      );
      if (!pinned) {
        onConnected?.(connection);
        onClose();
        return;
      }
      // The key is saved: drop the form's copy of it before the done step.
      setFields({});
      createKey.reset();
      setCreated({ connection, agentChats: agentChats ? await enableAgentChats(connection) : "off" });
    } catch (err) {
      if (isOrgConnectionsDisabled(err)) {
        onOrgConnectionsDisabled?.();
        setError(`Adding connections for ${owner?.orgName ?? "an organization"} isn't enabled on this deployment yet.`);
      } else if (pinned && SERVER_HOSTS_ERROR.test(connectionErrorMessage(err))) {
        // The server's word on the list (it applies rules this form doesn't).
        setHostError(connectionErrorMessage(err));
      } else {
        setError(connectionErrorMessage(err));
      }
    }
  };

  const submitMint = async (event: FormEvent) => {
    event.preventDefault();
    setError(null);
    try {
      const connection = createdConnection(
        await mintKey.mutateAsync({ integrationId: target.integrationId, name: name.trim() || target.displayName }),
      );
      onConnected?.(connection);
      onClose();
    } catch (err) {
      setError(connectionErrorMessage(err));
    }
  };

  // Minting acts as the signed-in person, so it is offered for their own
  // connections only, never an organization's.
  const mints = active?.kind === "api_key" && active.reliantMints === true && !owner && !pasteKey;

  /**
   * The connection exists by now, so a failure here never undoes it: it is
   * reported on the done step, and the grant can be made later. A server that
   * predates the grant RPCs answers Unimplemented, said in plain words.
   */
  const enableAgentChats = async (connection: Connection): Promise<string> => {
    try {
      await setAttendedAgentAccess.mutateAsync({ connectionId: connection.id, enabled: true, ownerOrgId: owner?.orgId });
      return "on";
    } catch (err) {
      if (err instanceof ConnectError && err.code === Code.Unimplemented) {
        return "Agent chats can't be given this key on this deployment yet. The connection is saved without it.";
      }
      return `The connection is saved, but agent chats weren't given it: ${connectionErrorMessage(err)}`;
    }
  };

  // The done step hands the connection to the caller when it is dismissed,
  // however it is dismissed: a caller may unmount the dialog on onConnected.
  const finish = () => {
    if (created) onConnected?.(created.connection);
    onClose();
  };

  const fieldLabels = active ? Object.entries(active.fieldLabels).filter(([key]) => !(offersHeader && key === "header")) : [];
  const keyFields: Array<[string, string]> =
    fieldLabels.length > 0 ? fieldLabels : active?.kind === "basic" ? [["username", "Username"], ["password", "Password"]] : [["api_key", "API key"]];
  const unavailable = methods.filter((m) => !m.available);
  // Env-var names mean something to whoever runs this deployment, and nothing
  // to anyone else; a dev deployment is run by the person looking at it.
  const operatorReasons = getIsDev() ? unavailable.filter((m) => m.unavailableReason) : [];

  return (
    <Modal
      open
      onClose={created ? finish : onClose}
      size="md"
      title={
        // Wraps rather than truncating: a phone has room for the icon or the whole title, not both on one line.
        <span className="flex items-center gap-3 whitespace-normal">
          <IntegrationIcon hint={target.icon ?? target.integrationId} />
          <span className="min-w-0">
            {target.duplicateOf
              ? "Duplicate with new hosts"
              : owner
                ? `Connect ${target.displayName} for ${owner.orgName}`
                : `Connect ${target.displayName}`}
          </span>
        </span>
      }
    >
      {created ? (
        <PinnedConnectionSaved
          connection={created.connection}
          agentChats={created.agentChats}
          owner={owner}
          onDone={finish}
        />
      ) : entryQuery.isLoading ? (
        <div role="status" className="flex items-center gap-2 text-sm text-muted-foreground">
          <Loader2 className="h-4 w-4 animate-spin motion-reduce:animate-none" aria-hidden /> Loading connection options…
        </div>
      ) : entryQuery.isError ? (
        <div role="alert" className="space-y-3 text-sm">
          <p className="text-foreground">Couldn't load how to connect {target.displayName}.</p>
          <Button variant="outline" size="sm" onClick={() => void entryQuery.refetch()}>Retry</Button>
        </div>
      ) : methods.length === 0 ? (
        <p className="text-sm text-muted-foreground">{target.displayName} needs no connection.</p>
      ) : !active ? (
        <div className="space-y-4">
          <div role="alert" className="space-y-1 text-sm">
            <p className="font-medium text-foreground">{target.displayName} can't be connected on this deployment yet.</p>
            <p className="text-muted-foreground">
              None of the ways to connect it are set up here. Whoever runs this Reliant deployment can turn one on; until then, steps that use{" "}
              {target.displayName} can be built but won't run.
            </p>
          </div>
          <OperatorReasons methods={operatorReasons} />
          <div className="flex justify-end border-t border-border pt-4">
            <Button type="button" variant="outline" onClick={onClose}>
              Close
            </Button>
          </div>
        </div>
      ) : (
        <div className="space-y-5">
          {methods.length > 1 && (
            <div role="radiogroup" aria-label="How to connect" className="flex flex-wrap gap-2">
              {methods.map((method) => (
                <button
                  key={method.kind}
                  type="button"
                  role="radio"
                  aria-checked={active?.kind === method.kind}
                  disabled={!method.available}
                  onClick={() => setChosen(method.kind)}
                  // The chosen method is a selection, not an action: an ink
                  // wash with a blue edge, so it never reads as the dialog's button.
                  className={
                    active?.kind === method.kind
                      ? "rounded-md border border-primary bg-foreground/5 px-3 py-1.5 text-sm font-medium text-foreground"
                      : "rounded-md border border-border px-3 py-1.5 text-sm text-foreground hover:bg-foreground/5 disabled:cursor-not-allowed disabled:opacity-60"
                  }
                >
                  {METHOD_LABEL[method.kind]}
                </button>
              ))}
            </div>
          )}

          {unavailable.length > 0 && (
            <CardInset>
              <ul className="space-y-1 text-xs text-muted-foreground">
                {unavailable.map((m) => (
                  <li key={m.kind}>{unavailableMethodMessage(m.kind, target.displayName)}</li>
                ))}
              </ul>
              <OperatorReasons methods={operatorReasons} />
            </CardInset>
          )}

          {active.kind === "delegated" ? (
            target.integrationId === "github" && !owner ? (
              <DelegatedGitHub redirectAfter={redirectAfter ?? currentPath()} onClose={onClose} />
            ) : (
              <div className="space-y-4">
                <p className="text-sm text-foreground">
                  Reliant connects {target.displayName} for you through your signed-in account. There is nothing to set up.
                </p>
                <div className="flex justify-end border-t border-border pt-4">
                  <Button type="button" variant="primary" onClick={onClose}>
                    Done
                  </Button>
                </div>
              </div>
            )
          ) : (
            <form
              onSubmit={active.kind === "oauth2" ? (e) => { e.preventDefault(); void startOAuth(); } : mints ? submitMint : submitKey}
              className="space-y-4"
            >
              {target.duplicateOf && (
                <p className="text-sm text-muted-foreground">
                  A new connection like <span className="font-medium text-foreground">{target.duplicateOf.name}</span>, with
                  the hosts you list. Paste the key again: a saved key is never read back. The old connection stays as it is;
                  remove it once the new one works.
                </p>
              )}
              <ConnectField id="connect-name" label="Name" hint="So you can tell connections apart.">
                <input
                  id="connect-name"
                  value={name}
                  onChange={(e) => setName(e.target.value)}
                  placeholder={`My ${target.displayName}`}
                  className="cpv2-field-input w-full"
                />
              </ConnectField>

              {active.kind === "oauth2" &&
                params.map((param) => (
                  <ConnectField key={param.name} id={`connect-param-${param.name}`} label={param.displayName} hint={param.description}>
                    <input
                      id={`connect-param-${param.name}`}
                      value={paramValues[param.name] ?? param.defaultValue}
                      onChange={(e) => setParamValues((prev) => ({ ...prev, [param.name]: e.target.value }))}
                      required={param.required}
                      className="cpv2-field-input w-full"
                    />
                  </ConnectField>
                ))}

              {mints && (
                <div className="space-y-2 text-sm">
                  <p className="text-foreground">
                    Reliant creates an access token for you that can only do what {target.displayName} needs, and revokes it when you remove
                    this connection. You'll see it under Settings → Access tokens.
                  </p>
                  <button type="button" onClick={() => setPasteKey(true)} className="text-xs text-muted-foreground underline hover:text-foreground">
                    Paste an access token instead
                  </button>
                </div>
              )}

              {active.kind !== "oauth2" && !mints && (
                <>
                  {params.map((param) => (
                    <ConnectField key={param.name} id={`connect-param-${param.name}`} label={param.displayName} hint={param.description}>
                      <input
                        id={`connect-param-${param.name}`}
                        value={paramValues[param.name] ?? param.defaultValue}
                        onChange={(e) => setParamValues((prev) => ({ ...prev, [param.name]: e.target.value }))}
                        required={param.required}
                        className="cpv2-field-input w-full"
                      />
                    </ConnectField>
                  ))}
                  {pinned && (
                    <AllowedHostsField
                      hosts={hosts}
                      draft={hostDraft}
                      error={hostError}
                      news={hostNews}
                      onDraftChange={(value) => {
                        setHostDraft(value);
                        setHostError(null);
                      }}
                      onAdd={addHosts}
                      onRemove={removeHost}
                    />
                  )}
                  {keyFields.map(([key, label]) => (
                    <ConnectField key={key} id={`connect-field-${key}`} label={label}>
                      <input
                        id={`connect-field-${key}`}
                        type={key === "username" ? "text" : "password"}
                        autoComplete="off"
                        value={fields[key] ?? ""}
                        onChange={(e) => setFields((prev) => ({ ...prev, [key]: e.target.value }))}
                        required
                        className="cpv2-field-input w-full font-mono"
                      />
                    </ConnectField>
                  ))}
                  {offersHeader && (
                    <ConnectField id="connect-header" label="Send the key as" hint="The header the API expects; its docs say which.">
                      <select
                        id="connect-header"
                        value={header}
                        onChange={(e) => setHeader(e.target.value)}
                        className="cpv2-field-select w-full font-mono"
                      >
                        {API_KEY_HEADERS.map((option) => (
                          <option key={option.value} value={option.value}>
                            {option.label}
                          </option>
                        ))}
                      </select>
                    </ConnectField>
                  )}
                  <p className="flex items-center gap-1.5 text-xs text-muted-foreground">
                    <KeyRound className="h-3.5 w-3.5" aria-hidden /> Stored encrypted. Reliant never shows it again.
                  </p>
                  {pinned && (
                    <div className="forge-ui border-t border-border pt-4">
                      <ToggleSwitch
                        checked={agentChats}
                        onChange={setAgentChats}
                        label={owner ? "Members' agent chats may use it" : "Your agent chats may use it"}
                        description={
                          owner
                            ? `Off: only workflows an admin grants it to can use the key. On: any ${owner.orgName} member's own agent chat can too, to these hosts only.`
                            : "Off: only workflows you grant it to can use the key. On: your own agent chats can too, to these hosts only."
                        }
                      />
                    </div>
                  )}
                </>
              )}

              {active.kind === "oauth2" && redirecting && inSystemBrowser && (
                <p role="status" className="flex items-center gap-2 text-sm text-muted-foreground">
                  <Loader2 className="h-4 w-4 animate-spin motion-reduce:animate-none" aria-hidden />
                  Finish signing in to {target.displayName} in your browser. This will update when you're done.
                </p>
              )}

              {error && (
                <p role="alert" className="text-sm text-destructive-ink">
                  {error}
                </p>
              )}

              <div className="flex justify-end gap-2 border-t border-border pt-4">
                <Button
                  type="button"
                  variant="outline"
                  onClick={redirecting && inSystemBrowser ? cancelOAuth : onClose}
                >
                  Cancel
                </Button>
                {active.kind === "oauth2" ? (
                  <Button type="submit" variant="primary" disabled={redirecting} rightIcon={<ExternalLink />}>
                    {redirecting ? (inSystemBrowser ? "Waiting for browser…" : "Opening…") : `Continue to ${target.displayName}`}
                  </Button>
                ) : mints ? (
                  <Button type="submit" variant="primary" disabled={mintKey.isPending}>
                    {mintKey.isPending ? "Connecting…" : "Connect with my Reliant account"}
                  </Button>
                ) : (
                  <Button type="submit" variant="primary" disabled={createKey.isPending || setAttendedAgentAccess.isPending}>
                    {createKey.isPending || setAttendedAgentAccess.isPending ? "Saving…" : "Save connection"}
                  </Button>
                )}
              </div>
            </form>
          )}
        </div>
      )}
    </Modal>
  );
}

/**
 * Hosted GitHub has no connection to make: runs use the GitHub account linked
 * to the person's Reliant account (control-plane's git credential, which the
 * worker's delegated broker asks for at call time). So this says which
 * account that is, or, when none is linked yet, links one here: without it
 * every GitHub step fails, and "nothing to set up" would be untrue.
 */
function DelegatedGitHub({ redirectAfter, onClose }: { redirectAfter: string; onClose: () => void }) {
  const credential = useGitHubCredential();
  const [linking, setLinking] = useState(false);
  const [error, setError] = useState<string | null>(null);
  // A desktop link waits on a loopback receiver; closing the dialog releases it.
  const pending = useRef<AbortController | null>(null);
  useEffect(() => () => pending.current?.abort(), []);

  const link = async () => {
    setError(null);
    setLinking(true);
    const controller = new AbortController();
    pending.current = controller;
    const outcome = await connectGitHub({ returnTo: redirectAfter, signal: controller.signal });
    if (pending.current === controller) pending.current = null;
    if (outcome.kind === "redirecting") return;
    if (outcome.kind === "error") setError(outcome.message);
    if (outcome.kind === "connected") await credential.refresh();
    setLinking(false);
  };

  const manage = (
    <a href={settingsPath("git-connections")} className="text-sm font-medium text-primary-ink hover:underline">
      Manage in Settings
    </a>
  );

  if (credential.isLoading) {
    return (
      <div role="status" className="flex items-center gap-2 text-sm text-muted-foreground">
        <Loader2 className="h-4 w-4 animate-spin motion-reduce:animate-none" aria-hidden /> Checking your GitHub account…
      </div>
    );
  }

  if (credential.isError) {
    return (
      <div className="space-y-4">
        <p role="alert" className="text-sm text-foreground">
          Couldn't check which GitHub account is linked to your Reliant account.
        </p>
        <div className="flex items-center justify-between gap-2 border-t border-border pt-4">
          {manage}
          <Button type="button" variant="outline" onClick={() => void credential.refresh()}>
            Retry
          </Button>
        </div>
      </div>
    );
  }

  if (credential.hasToken) {
    const notInstalled = credential.kind === "github_app" && credential.installations.length === 0;
    return (
      <div className="space-y-4">
        <div className="space-y-1 text-sm">
          <p className="font-medium text-foreground">
            {credential.accountLogin ? `Connected as ${credential.accountLogin}` : "GitHub is connected"}
          </p>
          <p className="text-muted-foreground">
            Workflows and agents use the GitHub account linked to your Reliant account. There is nothing more to set up.
          </p>
        </div>
        {notInstalled && (
          <CardInset className="text-sm">
            <p className="text-foreground">The Reliant GitHub App isn't installed on any of your accounts yet, so it can't reach your repositories.</p>
            {credential.installUrl && (
              <a
                href={credential.installUrl}
                target="_blank"
                rel="noreferrer"
                className="mt-1 inline-flex items-center gap-1 text-sm font-medium text-primary-ink hover:underline"
              >
                Install it on GitHub <ExternalLink className="h-3.5 w-3.5" aria-hidden />
              </a>
            )}
          </CardInset>
        )}
        <div className="flex items-center justify-between gap-2 border-t border-border pt-4">
          {manage}
          <Button type="button" variant="primary" onClick={onClose}>
            Done
          </Button>
        </div>
      </div>
    );
  }

  return (
    <div className="space-y-4">
      <div className="space-y-1 text-sm">
        <p className="font-medium text-foreground">Link your GitHub account</p>
        <p className="text-muted-foreground">
          Reliant connects GitHub through the GitHub account linked to your Reliant account, and none is linked yet. Steps that
          use GitHub won't run until you link one.
        </p>
      </div>
      {error && (
        <p role="alert" className="text-sm text-destructive-ink">
          {error}
        </p>
      )}
      <div className="flex justify-end gap-2 border-t border-border pt-4">
        <Button type="button" variant="outline" onClick={onClose}>
          Cancel
        </Button>
        <Button
          type="button"
          variant="primary"
          disabled={linking}
          onClick={() => void link()}
          rightIcon={<ExternalLink className="h-3.5 w-3.5" aria-hidden />}
        >
          {linking ? "Opening GitHub…" : "Link GitHub"}
        </Button>
      </div>
    </div>
  );
}

/** The operator's version (which settings are missing), on a dev deployment only. */
function OperatorReasons({ methods }: { methods: AuthMethod[] }) {
  if (methods.length === 0) return null;
  return (
    <details className="mt-2 text-xs text-muted-foreground">
      <summary className="cursor-pointer select-none">Setup details (dev deployment)</summary>
      <ul className="mt-1 space-y-1 font-mono">
        {methods.map((m) => (
          <li key={m.kind}>
            {METHOD_LABEL[m.kind]}: {m.unavailableReason}
          </li>
        ))}
      </ul>
    </details>
  );
}

/**
 * A server refusal that is about the allowed-hosts list: `allowed hosts: …`,
 * `allowed host 2: …` or `allowed host "github.io": …`. Anything else is the
 * form's error, not the field's.
 */
const SERVER_HOSTS_ERROR = /^allowed hosts?\b/i;

const sentence = (text: string) => text.charAt(0).toUpperCase() + text.slice(1);

/**
 * The field's error for the first problem of an add. It points at what is
 * left in the field, never quoting it: "This entry" when one is left, its
 * place among them when several are. A cleared entry's reason says so.
 */
function hostProblemMessage(problem: { reason: string; keptIndex: number | null }, keptCount: number): string {
  if (problem.keptIndex === null) return sentence(problem.reason);
  if (keptCount <= 1) return `This entry: ${problem.reason}`;
  return `Entry ${problem.keptIndex + 1} in the field: ${problem.reason}`;
}

/**
 * The required hosts list: chips, plus a field that adds an entry on Enter,
 * a comma or a space, on paste (one or many, at the caret) and on leaving it.
 * Backspace in the empty field takes the last chip back. Each add and remove
 * is announced politely; removing a chip puts focus back in the field.
 */
function AllowedHostsField({
  hosts,
  draft,
  error,
  news,
  onDraftChange,
  onAdd,
  onRemove,
}: {
  hosts: string[];
  draft: string;
  error: string | null;
  /** What the last add or remove did, for the live region. */
  news: string;
  onDraftChange: (value: string) => void;
  onAdd: (text: string) => void;
  onRemove: (host: string) => void;
}) {
  const id = "connect-allowed-hosts";
  const inputRef = useRef<HTMLInputElement>(null);
  const onKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.key === "Enter" || event.key === "," || event.key === " ") {
      if (draft.trim() === "") {
        if (event.key !== "Enter") event.preventDefault();
        return;
      }
      event.preventDefault();
      onAdd(draft);
    } else if (event.key === "Backspace" && draft === "" && hosts.length > 0) {
      event.preventDefault();
      const last = hosts[hosts.length - 1];
      onRemove(last);
      onDraftChange(last);
    }
  };
  // The pasted text goes where the caret (or selection) is, as a paste
  // would; then everything in the field is added.
  const onPaste = (event: ClipboardEvent<HTMLInputElement>) => {
    event.preventDefault();
    const input = event.currentTarget;
    const start = input.selectionStart ?? draft.length;
    const end = input.selectionEnd ?? start;
    onAdd(draft.slice(0, start) + event.clipboardData.getData("text") + draft.slice(end));
  };

  return (
    <div className={cn("space-y-1.5", error && "cpv2-field--invalid")}>
      <label htmlFor={id} className="block text-sm font-medium text-foreground">
        Allowed hosts
      </label>
      <div className="cpv2-field-input flex flex-wrap items-center gap-1.5 focus-within:ring-2 focus-within:ring-ring">
        {hosts.length > 0 && (
          <ul className="flex max-w-full flex-wrap gap-1.5" aria-label="Allowed hosts">
            {hosts.map((host) => (
              <li
                key={host}
                className="inline-flex max-w-full items-center gap-1 rounded-md bg-foreground/5 py-0.5 pl-2 pr-1 font-mono text-ui text-foreground"
              >
                <span className="min-w-0 break-all">{host}</span>
                <button
                  type="button"
                  onClick={() => {
                    onRemove(host);
                    inputRef.current?.focus();
                  }}
                  aria-label={`Remove ${host}`}
                  className="shrink-0 rounded-md p-0.5 text-muted-foreground hover:bg-foreground/5 hover:text-foreground"
                >
                  <X className="h-3.5 w-3.5" aria-hidden />
                </button>
              </li>
            ))}
          </ul>
        )}
        <input
          ref={inputRef}
          id={id}
          value={draft}
          onChange={(e) => onDraftChange(e.target.value)}
          onKeyDown={onKeyDown}
          onPaste={onPaste}
          onBlur={() => {
            if (draft.trim()) onAdd(draft);
          }}
          placeholder={hosts.length === 0 ? "api.example.com" : ""}
          aria-required
          aria-invalid={error ? true : undefined}
          aria-describedby={`${id}-hint${error ? ` ${id}-error` : ""}`}
          autoComplete="off"
          spellCheck={false}
          className="min-w-[10rem] flex-1 bg-transparent font-mono text-foreground outline-none placeholder:text-muted-foreground"
        />
      </div>
      {error && (
        <p id={`${id}-error`} role="alert" className="text-xs text-destructive-ink">
          {error}
        </p>
      )}
      <p id={`${id}-hint`} className="text-xs text-muted-foreground">
        The key is only ever sent to these hosts over HTTPS. Hosts can&apos;t be changed later; to change them, create a new
        connection.
      </p>
      <p className="sr-only" aria-live="polite" data-testid="allowed-hosts-news">
        {news}
      </p>
    </div>
  );
}

/** The done step for a host-pinned key: what it reaches, and that nothing may use it yet. */
function PinnedConnectionSaved({
  connection,
  agentChats,
  owner,
  onDone,
}: {
  connection: Connection;
  /** "on", "off", or why turning agent chats on failed. */
  agentChats: string;
  owner?: { orgId: string; orgName: string };
  onDone: () => void;
}) {
  const hosts = connection.allowedHosts ?? [];
  // Said only when the server made it grants-only: a server that predates
  // access modes saved an ordinary connection, and the sentence would be false.
  const grantsOnly = connection.accessMode === "grants" && hosts.length > 0;
  return (
    <div className="space-y-4">
      <p role="status" className="text-sm font-medium text-foreground">
        Saved {connection.name}.
      </p>
      {hosts.length > 0 && (
        <p className="text-sm text-muted-foreground">
          The key is only sent to{" "}
          {hosts.map((host, i) => (
            <span key={host}>
              {i > 0 && ", "}
              <code className="break-all font-mono text-foreground">{host}</code>
            </span>
          ))}
          .
        </p>
      )}
      {(grantsOnly || agentChats === "on") && (
        <CardInset>
          {grantsOnly && (
            <p className="text-sm text-foreground">
              {owner
                ? "No workflow can use this key until an admin grants it to that workflow."
                : "No workflow can use this key until you grant it to that workflow."}
            </p>
          )}
          {agentChats === "on" && (
            <p className={cn("text-sm text-muted-foreground", grantsOnly && "mt-1")}>
              {owner ? `${owner.orgName} members' agent chats may use it.` : "Your agent chats may use it."}
            </p>
          )}
        </CardInset>
      )}
      {agentChats !== "on" && agentChats !== "off" && <p className="text-sm text-warning-ink">{agentChats}</p>}
      <div className="flex justify-end border-t border-border pt-4">
        <Button type="button" variant="primary" onClick={onDone}>
          Done
        </Button>
      </div>
    </div>
  );
}

function ConnectField({ id, label, hint, children }: { id: string; label: string; hint?: string; children: React.ReactNode }) {
  return (
    <div className="space-y-1.5">
      <label htmlFor={id} className="block text-sm font-medium text-foreground">{label}</label>
      {children}
      {hint && <p className="text-xs text-muted-foreground">{hint}</p>}
    </div>
  );
}
