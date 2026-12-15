// Copyright (c) 2026 Reliant Labs

/**
 * Settings › Engine apps: the active org's Reliant Engine apps and their app
 * keys, the first step of the Engine quickstart (docs/sdk/engine.mdx).
 *
 *   Apps   service accounts of the org (control-plane ServiceAccountService):
 *          create, delete. An app acts as itself, never as the person who
 *          made it, and keeps working after they leave.
 *   Keys   each app's `rlat_` keys: name, scopes, created, last used, expiry,
 *          revoked. Create (a scope picker bounded by the server's grantable
 *          scopes), rotate and revoke, each destructive step confirmed. A new
 *          key's secret is shown once, with a copy button, and never again.
 *
 * Only an admin or owner of an org holding the `service_accounts`
 * entitlement sees it (hooks/useEngineAppsAccess); a deep link anyone else follows
 * says why instead. The server refuses every rpc to anyone else regardless.
 *
 * Keyed by org: a switch remounts the page, so nothing of one org (a secret
 * on screen included) is shown in the next.
 */

import { useState, type ReactNode } from "react";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { Check, Copy, KeyRound, Plus } from "lucide-react";

import Button from "@/components/forge-ui/button";
import { type EngineAppsAccess, useEngineAppsAccess } from "@/hooks/useEngineAppsAccess";
import { orgQueryEnabled, useOrgScope } from "@/lib/orgScope";
import ConfirmationDialog from "@/components/forge-ui/confirmation_dialog";
import { formatRelativeTime } from "@/lib/relativeTime";
import {
  defaultEngineKeyScopes,
  type EngineApp,
  type EngineAppKey,
  type EngineKeyScope,
  engineAppsErrorMessage,
  isKeyLive,
  keysByApp,
  type MintedEngineAppKey,
  offeredEngineKeyScopes,
} from "@/services/controlPlane/serviceAccounts";

import { SettingsPageHeader } from "../../SettingsPageHeader";
import { useServiceAccountsApi } from "./serviceAccountsApiContext";

const TITLE = "Engine apps";
const DESCRIPTION =
  "Apps you build on the Reliant Engine call it with an app key. An app acts as itself, not as you: its runs are its own, and its keys keep working after you leave the organization.";

const EXPIRY_OPTIONS = [
  { days: 30, label: "30 days" },
  { days: 90, label: "90 days" },
  { days: 365, label: "1 year" },
  { days: null, label: "Never" },
] as const;

export const engineAppsKeys = {
  all: (orgId: string) => ["engine-apps", orgId] as const,
  apps: (orgId: string) => ["engine-apps", orgId, "apps"] as const,
  keys: (orgId: string) => ["engine-apps", orgId, "keys"] as const,
};

const inputClass =
  "w-full rounded-md border border-border bg-background px-3 py-1.5 text-ui text-foreground placeholder:text-muted-foreground";

export function EngineAppsPage() {
  const access = useEngineAppsAccess();
  if (!access.enabled || !access.orgId) return <EngineAppsGate access={access} />;
  return <EngineApps key={access.orgId} orgId={access.orgId} orgName={access.orgName ?? "this organization"} />;
}

/** Why the page shows nothing to manage: loading, or which gate is shut. */
function EngineAppsGate({ access }: { access: EngineAppsAccess }) {
  const message = access.loading
    ? "Loading…"
    : !access.available
      ? "This version of Reliant cannot manage Engine apps yet."
      : !access.orgId
        ? "You're not in an organization yet."
        : !access.isAdmin
          ? "Only an admin or owner of the organization can manage its Engine apps."
          : `Engine apps are not enabled for ${access.orgName ?? "this organization"}. Reliant enables them on request.`;
  return (
    <div className="space-y-6" data-testid="engine-apps-gate">
      <SettingsPageHeader title={TITLE} description={DESCRIPTION} />
      <p className="text-ui text-muted-foreground" role="status">
        {message}
      </p>
    </div>
  );
}

type Pending =
  | { kind: "revoke"; key: EngineAppKey }
  | { kind: "rotate"; key: EngineAppKey; app: EngineApp }
  | { kind: "delete"; app: EngineApp; liveKeys: number };

function EngineApps({ orgId, orgName }: { orgId: string; orgName: string }) {
  const api = useServiceAccountsApi();
  const qc = useQueryClient();
  // The gate already waited for the org; the reads say so too (orgScopedQueries.guard).
  const org = useOrgScope();
  const enabled = orgQueryEnabled(org);
  const apps = useQuery({ queryKey: engineAppsKeys.apps(orgId), queryFn: () => api.listApps(orgId), enabled });
  const keys = useQuery({ queryKey: engineAppsKeys.keys(orgId), queryFn: () => api.listKeys(orgId), enabled });
  const refresh = () => void qc.invalidateQueries({ queryKey: engineAppsKeys.all(orgId) });

  // The one secret on screen, beside the app it belongs to, until dismissed.
  const [minted, setMinted] = useState<(MintedEngineAppKey & { rotated: boolean }) | null>(null);
  const [pending, setPending] = useState<Pending | null>(null);
  const [newKeyFor, setNewKeyFor] = useState<string | null>(null);

  const confirm = useMutation({
    mutationFn: async (p: Pending) => {
      if (p.kind === "revoke") await api.revokeKey({ orgId, id: p.key.id });
      else if (p.kind === "delete") await api.deleteApp({ orgId, id: p.app.id });
      else return api.rotateKey({ orgId, id: p.key.id });
      return null;
    },
    onSuccess: (rotated, p) => {
      if (rotated) setMinted({ ...rotated, rotated: true });
      else if (minted && ((p.kind === "revoke" && minted.key.id === p.key.id) || (p.kind === "delete" && minted.key.appId === p.app.id))) setMinted(null);
      setPending(null);
      refresh();
    },
  });

  const grantable = apps.data?.grantableScopes ?? [];
  const offered = offeredEngineKeyScopes(grantable);
  const byApp = keysByApp(keys.data ?? []);
  const list = apps.data?.apps ?? [];

  return (
    <div className="space-y-6" data-testid="engine-apps-page">
      <SettingsPageHeader title={TITLE} description={DESCRIPTION} />

      <CreateAppPanel orgId={orgId} orgName={orgName} primary={list.length === 0} onCreated={refresh} />

      {apps.isPending || keys.isPending ? (
        <p className="text-ui text-muted-foreground" role="status">
          Loading apps…
        </p>
      ) : apps.isError || keys.isError ? (
        <p className="text-ui text-destructive" role="alert">
          Could not load the apps. {engineAppsErrorMessage(apps.error ?? keys.error)}
        </p>
      ) : list.length === 0 ? (
        <p className="text-ui text-muted-foreground" data-testid="engine-apps-empty">
          No apps yet. Create one, then give it a key.
        </p>
      ) : (
        list.map((app) => (
          <AppPanel
            key={app.id}
            app={app}
            keys={byApp.get(app.id) ?? []}
            minted={minted?.key.appId === app.id ? minted : null}
            onDismissMinted={() => setMinted(null)}
            creatingKey={newKeyFor === app.id}
            onNewKey={() => setNewKeyFor(app.id)}
            newKeyForm={
              newKeyFor === app.id && (
                <CreateKeyForm
                  orgId={orgId}
                  app={app}
                  offered={offered}
                  onCancel={() => setNewKeyFor(null)}
                  onCreated={(m) => {
                    setMinted({ ...m, rotated: false });
                    setNewKeyFor(null);
                    refresh();
                  }}
                />
              )
            }
            onRevoke={(key) => setPending({ kind: "revoke", key })}
            onRotate={(key) => setPending({ kind: "rotate", key, app })}
            onDelete={() => setPending({ kind: "delete", app, liveKeys: (byApp.get(app.id) ?? []).filter((k) => isKeyLive(k)).length })}
          />
        ))
      )}

      {confirm.isError && (
        <p className="text-ui text-destructive" role="alert">
          {engineAppsErrorMessage(confirm.error)}
        </p>
      )}

      <ConfirmationDialog
        open={pending !== null}
        loading={confirm.isPending}
        onCancel={() => {
          setPending(null);
          confirm.reset();
        }}
        onConfirm={() => pending && confirm.mutate(pending)}
        {...confirmCopy(pending)}
      />
    </div>
  );
}

function confirmCopy(p: Pending | null): { title: string; description: string; confirmLabel: string; variant: "danger" | "warning" } {
  if (p?.kind === "rotate") {
    return {
      title: `Rotate the key "${p.key.name}"?`,
      description:
        "A new key with the same name, scopes and expiry is created, and this one stops working at once. Put the new key in your app straight away.",
      confirmLabel: "Rotate key",
      variant: "warning",
    };
  }
  if (p?.kind === "delete") {
    const keys = p.liveKeys === 1 ? "its 1 live key" : `its ${p.liveKeys} live keys`;
    return {
      title: `Delete the app "${p.app.name}"?`,
      description: `This revokes ${keys} at once, so anything calling the Engine with them stops working. It cannot be undone.`,
      confirmLabel: "Delete app",
      variant: "danger",
    };
  }
  return {
    title: p ? `Revoke the key "${p.key.name}"?` : "Revoke the key?",
    description: "It stops working at once, and anything calling the Engine with it is refused. It cannot be undone.",
    confirmLabel: "Revoke key",
    variant: "danger",
  };
}

function CreateAppPanel({ orgId, orgName, primary, onCreated }: { orgId: string; orgName: string; primary: boolean; onCreated: () => void }) {
  const api = useServiceAccountsApi();
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const create = useMutation({
    mutationFn: () => api.createApp({ orgId, name: name.trim(), description: description.trim() }),
    onSuccess: () => {
      setName("");
      setDescription("");
      onCreated();
    },
  });
  return (
    <section className="space-y-4 rounded-xl border border-border bg-card p-4" aria-labelledby="engine-app-create">
      <div>
        <h2 id="engine-app-create" className="text-section text-foreground">
          Create an app
        </h2>
        <p className="text-meta text-muted-foreground">One app per product or service that calls the Engine for {orgName}.</p>
      </div>
      <form
        className="space-y-3"
        onSubmit={(e) => {
          e.preventDefault();
          if (name.trim()) create.mutate();
        }}
      >
        <label className="block space-y-1">
          <span className="text-ui text-muted-foreground">Name</span>
          <input value={name} onChange={(e) => setName(e.target.value)} maxLength={128} placeholder="support-bot" className={inputClass} data-testid="engine-app-name" />
        </label>
        <label className="block space-y-1">
          <span className="text-ui text-muted-foreground">Description (optional)</span>
          <input
            value={description}
            onChange={(e) => setDescription(e.target.value)}
            placeholder="What it does, who owns it"
            className={inputClass}
            data-testid="engine-app-description"
          />
        </label>
        <div className="forge-ui">
          <Button type="submit" variant={primary ? "primary" : "secondary"} loading={create.isPending} disabled={!name.trim()} leftIcon={<Plus aria-hidden="true" />}>
            Create app
          </Button>
        </div>
        {create.isError && (
          <p role="alert" className="text-ui text-destructive">
            Could not create the app. {engineAppsErrorMessage(create.error)}
          </p>
        )}
      </form>
    </section>
  );
}

function AppPanel({
  app,
  keys,
  minted,
  onDismissMinted,
  creatingKey,
  onNewKey,
  newKeyForm,
  onRevoke,
  onRotate,
  onDelete,
}: {
  app: EngineApp;
  keys: EngineAppKey[];
  minted: (MintedEngineAppKey & { rotated: boolean }) | null;
  onDismissMinted: () => void;
  creatingKey: boolean;
  onNewKey: () => void;
  newKeyForm: ReactNode;
  onRevoke: (key: EngineAppKey) => void;
  onRotate: (key: EngineAppKey) => void;
  onDelete: () => void;
}) {
  const headingId = `engine-app-${app.id}`;
  return (
    <section className="rounded-xl border border-border bg-card" aria-labelledby={headingId} data-testid={`engine-app-${app.id}`}>
      <div className="flex flex-wrap items-start gap-3 border-b border-border px-4 py-3">
        <div className="min-w-0 flex-1">
          <h2 id={headingId} className="text-section text-foreground">
            {app.name}
          </h2>
          <p className="text-meta text-muted-foreground">
            {app.description ? `${app.description} · ` : ""}
            {app.createdAt ? `Created ${app.createdAt.toLocaleDateString()}` : ""}
          </p>
        </div>
        <div className="forge-ui flex items-center gap-2">
          {!creatingKey && (
            <Button size="sm" variant="outline" leftIcon={<KeyRound aria-hidden="true" />} onClick={onNewKey}>
              New key
            </Button>
          )}
          <Button size="sm" variant="ghost" onClick={onDelete} aria-label={`Delete app ${app.name}`}>
            Delete app
          </Button>
        </div>
      </div>
      {minted && <MintedKeyNotice minted={minted} onDismiss={onDismissMinted} />}
      {newKeyForm}
      {keys.length === 0 ? (
        <p className="px-4 py-3 text-ui text-muted-foreground">No keys yet.</p>
      ) : (
        <ul className="divide-y divide-border-subtle" aria-label={`Keys of ${app.name}`}>
          {keys.map((key) => (
            <KeyRow key={key.id} engineKey={key} onRevoke={() => onRevoke(key)} onRotate={() => onRotate(key)} />
          ))}
        </ul>
      )}
    </section>
  );
}

function keyStatus(key: EngineAppKey, nowMs: number): string {
  if (key.revokedAt) return `Revoked ${key.revokedAt.toLocaleDateString()}`;
  if (key.expiresAt && key.expiresAt.getTime() <= nowMs) return `Expired ${key.expiresAt.toLocaleDateString()}`;
  return key.expiresAt ? `Expires ${key.expiresAt.toLocaleDateString()}` : "No expiry";
}

function KeyRow({ engineKey: key, onRevoke, onRotate }: { engineKey: EngineAppKey; onRevoke: () => void; onRotate: () => void }) {
  const nowMs = Date.now();
  const live = isKeyLive(key, nowMs);
  return (
    <li className="flex flex-wrap items-center gap-3 px-4 py-3" data-testid={`engine-key-${key.id}`}>
      <div className="min-w-0 flex-1">
        <div className={live ? "text-ui text-foreground" : "text-ui text-muted-foreground"}>
          <span className="font-medium">{key.name}</span>{" "}
          <code className="ml-1 font-mono text-meta text-muted-foreground">{key.displayPrefix}…</code>
        </div>
        <div className="text-meta text-muted-foreground">
          <span>{key.scopes.join(", ")}</span>
        </div>
        <div className="text-meta text-muted-foreground" data-testid={`engine-key-${key.id}-meta`}>
          {key.createdAt ? `Created ${key.createdAt.toLocaleDateString()} · ` : ""}
          {key.lastUsedAt ? `Last used ${formatRelativeTime(key.lastUsedAt.toISOString(), nowMs)}` : "Never used"}
          {" · "}
          {keyStatus(key, nowMs)}
        </div>
      </div>
      {!key.revokedAt && (
        <div className="forge-ui flex items-center gap-2">
          {live && (
            <Button size="xs" variant="outline" onClick={onRotate} aria-label={`Rotate key ${key.name}`}>
              Rotate
            </Button>
          )}
          <Button size="xs" variant="ghost" onClick={onRevoke} aria-label={`Revoke key ${key.name}`}>
            Revoke
          </Button>
        </div>
      )}
    </li>
  );
}

function CreateKeyForm({
  orgId,
  app,
  offered,
  onCancel,
  onCreated,
}: {
  orgId: string;
  app: EngineApp;
  offered: EngineKeyScope[];
  onCancel: () => void;
  onCreated: (minted: MintedEngineAppKey) => void;
}) {
  const api = useServiceAccountsApi();
  const [name, setName] = useState("");
  const [scopes, setScopes] = useState<string[]>(() => defaultEngineKeyScopes(offered));
  const [expiresInDays, setExpiresInDays] = useState<number | null>(365);
  const create = useMutation({
    mutationFn: () =>
      api.createKey({
        orgId,
        appId: app.id,
        name: name.trim(),
        scopes,
        expiresAt: expiresInDays ? new Date(Date.now() + expiresInDays * 86_400_000) : undefined,
      }),
    onSuccess: onCreated,
  });
  const toggle = (scope: string) => setScopes((prev) => (prev.includes(scope) ? prev.filter((s) => s !== scope) : [...prev, scope]));
  const legendId = `engine-key-scopes-${app.id}`;

  return (
    <form
      className="space-y-3 border-b border-border bg-background px-4 py-3"
      aria-label={`New key for ${app.name}`}
      onSubmit={(e) => {
        e.preventDefault();
        if (name.trim() && scopes.length > 0) create.mutate();
      }}
    >
      <label className="block space-y-1">
        <span className="text-ui text-muted-foreground">Key name</span>
        <input value={name} onChange={(e) => setName(e.target.value)} maxLength={128} placeholder="production" className={inputClass} data-testid="engine-key-name" />
      </label>
      <fieldset className="space-y-1.5" aria-describedby={`${legendId}-note`}>
        <legend className="text-ui text-muted-foreground">Scopes</legend>
        <p id={`${legendId}-note`} className="text-meta text-muted-foreground">
          An app key can never approve, deny or answer anything an agent asks: only a person can.
        </p>
        {offered.length === 0 ? (
          <p className="text-ui text-muted-foreground">The server offers no scopes for app keys.</p>
        ) : (
          offered.map(({ scope, label }) => (
            <label key={scope} className="flex items-center gap-2 text-ui">
              <input type="checkbox" aria-label={scope} checked={scopes.includes(scope)} onChange={() => toggle(scope)} />
              <code className="font-mono text-meta">{scope}</code>
              <span className="text-muted-foreground">{label}</span>
            </label>
          ))
        )}
      </fieldset>
      <label className="flex items-center gap-2 text-ui">
        <span className="text-muted-foreground">Expires</span>
        <select
          value={expiresInDays ?? "never"}
          onChange={(e) => setExpiresInDays(e.target.value === "never" ? null : Number(e.target.value))}
          className="rounded-md border border-border bg-background px-2 py-1 text-ui"
          aria-label="Expires"
        >
          {EXPIRY_OPTIONS.map((o) => (
            <option key={o.label} value={o.days ?? "never"}>
              {o.label}
            </option>
          ))}
        </select>
      </label>
      <div className="forge-ui flex items-center gap-2">
        <Button type="submit" variant="primary" size="sm" loading={create.isPending} disabled={!name.trim() || scopes.length === 0}>
          Create key
        </Button>
        <Button type="button" variant="ghost" size="sm" onClick={onCancel} disabled={create.isPending}>
          Cancel
        </Button>
      </div>
      {create.isError && (
        <p role="alert" className="text-ui text-destructive">
          Could not create the key. {engineAppsErrorMessage(create.error)}
        </p>
      )}
    </form>
  );
}

/** A key's secret, this once: copy it, and say plainly it will not be shown again. */
function MintedKeyNotice({ minted, onDismiss }: { minted: MintedEngineAppKey & { rotated: boolean }; onDismiss: () => void }) {
  const [copied, setCopied] = useState(false);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(minted.secret);
      setCopied(true);
      window.setTimeout(() => setCopied(false), 1500);
    } catch {
      // Clipboard refused (an insecure origin, a policy): the text is selectable.
    }
  };
  return (
    <div className="space-y-2 border-b border-border px-4 py-3" role="region" aria-label="New key" data-testid="engine-key-secret">
      <p className="text-ui font-medium text-foreground">
        {minted.rotated ? `Key "${minted.key.name}" rotated. Copy the new key now.` : `Key "${minted.key.name}" created. Copy it now.`}
      </p>
      <p className="text-ui text-muted-foreground">
        You won&apos;t see this key again. Store it in your app&apos;s secrets; if it is lost, rotate the key.
      </p>
      <div className="flex min-w-0 items-center gap-2 rounded-md border border-border/60 bg-background px-3 py-2">
        <code className="min-w-0 flex-1 overflow-x-auto whitespace-nowrap font-mono text-code text-foreground" data-testid="engine-key-secret-value">
          {minted.secret}
        </code>
        <button
          type="button"
          onClick={() => void copy()}
          aria-label={copied ? "Copied" : "Copy key"}
          className="shrink-0 rounded-md p-1 text-muted-foreground hover:bg-foreground/5 hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring"
        >
          {copied ? <Check className="h-3.5 w-3.5" aria-hidden="true" /> : <Copy className="h-3.5 w-3.5" aria-hidden="true" />}
        </button>
      </div>
      <div className="forge-ui">
        <Button size="sm" variant="outline" onClick={onDismiss}>
          I&apos;ve copied it
        </Button>
      </div>
    </div>
  );
}
