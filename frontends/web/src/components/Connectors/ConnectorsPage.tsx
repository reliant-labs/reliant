// Copyright (c) 2026 Reliant Labs

/**
 * CONNECTORS: /connectors and /o/<org>/connectors, the Agents area's
 * Connectors row, and what Settings' Integrations and Tools (MCP) entries
 * open. One list, no tabs:
 *
 *   search                over what you have and what you can add
 *   needs attention       accounts and tools alike, one button each
 *   your connectors       one row per service; what you can do is inside
 *   add a connector       accounts, then tools
 *
 * Two systems sit underneath and stay separate (lib/connectors.ts joins them
 * for display only): accounts are ConnectionService's, run on Reliant's
 * servers and belong to a person or an org; tools are MCP servers, which the
 * person's machine connects to, and are read for the app's current project.
 * Either half can load or fail on its own without hiding the other.
 */

import { useEffect, useMemo, useRef, useState } from "react";
import { useNavigate, useRouter, useSearch } from "@tanstack/react-router";
import { ChevronLeft, Plus, Search, X } from "lucide-react";
import { toast } from "sonner";

import { connectionErrorMessage } from "@/hooks/connection-queries";
import { useNarrowViewport } from "@/hooks/useNarrowViewport";
import { hasAccount, productsSentence, searchConnectors, type AddEntry, type Connector } from "@/lib/connectors";
import { productGroups } from "@/lib/integrationProducts";
import { connectorsPath } from "@/lib/paths";

import Button from "../forge-ui/button";
import Modal from "../forge-ui/modal";
import { AreaShell } from "../Layout/AreaShell";
import { useRestoreProject, SettingsProjectScope } from "../Settings/SettingsProjectScope";
import { AccountsPanel } from "./AccountsPanel";
import { AddConnectors, EntryButton, FirstVisit, type AddHandlers } from "./AddConnectors";
import { AttentionPanel } from "./AttentionPanel";
import { Highlight, MachineNeed, StatusBadge } from "./connectorBits";
import { ConnectorMark } from "./ConnectorMark";
import { ConnectorRow, OtherWays } from "./ConnectorRow";
import { IntegrationProducts } from "./IntegrationProducts";
import { OtherWay } from "./OtherWay";
import { ToolPanel } from "./ToolPanel";
import { useConnectAccount } from "./useConnectAccount";
import { useConnectorsData } from "./useConnectorsData";
import { useMcpActions } from "./useMcpActions";

/** The route's page (routes.tsx): the view in the app's area chrome. */
export function ConnectorsPage() {
  return (
    // `wide` for a phone's narrower gutter; the page holds its own width.
    <AreaShell areaPath={connectorsPath()} areaLabel="Connectors" areaNoun="connectors" learn="connectors" wide>
      <div className="mx-auto w-full max-w-[60rem]">
        <ConnectorsView />
      </div>
    </AreaShell>
  );
}

export function ConnectorsView() {
  const data = useConnectorsData();
  const { model, project, org, accounts, tools } = data;
  const actions = useMcpActions(project?.id ?? null, data.recommended);
  const account = useConnectAccount(org);
  useRestoreProject();

  const [query, setQuery] = useState("");
  const [openKeys, setOpenKeys] = useState<ReadonlySet<string>>(new Set());
  const [otherWaysOf, setOtherWaysOf] = useState<AddEntry | null>(null);
  const listHeading = useRef<HTMLHeadingElement>(null);
  const searchRef = useRef<HTMLInputElement>(null);

  const projectName = project?.name ?? "this project";
  const toolsBlocked = project ? undefined : "Pick a project first to add a tool.";
  const recommendedByName = useMemo(() => new Map(data.recommended.map((entry) => [entry.name, entry])), [data.recommended]);
  const products = useMemo(() => productGroups(data.integrations), [data.integrations]);
  const mine = useMemo(() => data.connections.filter((connection) => connection.ownerKind === "user"), [data.connections]);

  const searching = query.trim().length > 0;
  const results = useMemo(() => (searching ? searchConnectors(model, query) : null), [model, query, searching]);
  // "Nothing connected" is only said once both halves have answered.
  const firstVisit = accounts.loaded && (tools.loaded || !project) && model.connectors.length === 0;

  // A phone opens a connector as its own screen, kept in the URL so Back
  // returns to the list; a wider page opens rows in place.
  const phone = useNarrowViewport();
  const screen = useConnectorScreen();
  const detail = phone ? model.connectors.find((connector) => connector.key === screen.key) : undefined;

  const toggle = (key: string) => {
    if (phone) {
      screen.open(key);
      return;
    }
    setOpenKeys((current) => {
      const next = new Set(current);
      if (!next.delete(key)) next.add(key);
      return next;
    });
  };

  // Closing the phone's screen puts focus back on the row it came from.
  const wasOpen = useRef<string | undefined>(undefined);
  useEffect(() => {
    const closed = !detail && wasOpen.current;
    wasOpen.current = detail?.key;
    if (closed) document.querySelector<HTMLElement>(`[data-testid="connector-${closed}"] button`)?.focus();
  }, [detail]);

  useOAuthReturn(model.connectors, (key) => {
    if (phone) screen.open(key);
    else setOpenKeys((current) => new Set(current).add(key));
  });

  const handlers: AddHandlers = {
    onConnect: (entry) => entry.integration && account.connect(entry.integration),
    onAdd: (entry) => entry.mcpEntry && actions.add(entry.mcpEntry),
    onOtherWays: setOtherWaysOf,
    onCustom: actions.addCustom,
    toolsBlocked,
    adding: actions.installing,
  };

  const panel = (connector: Connector) => {
    const accountHalf = hasAccount(connector);
    const group = products.find((entry) => entry.owner.id === connector.key);
    const toolPanels = connector.servers.map((server) => (
      <ToolPanel
        key={server.name}
        server={server}
        title={accountHalf || connector.servers.length > 1 ? server.name : connector.name}
        projectName={projectName}
        machine={data.machineName(server.daemonId)}
        recommendedByName={recommendedByName}
        actions={actions}
        onRemoved={() => listHeading.current?.focus()}
      />
    ));
    return (
      <>
        {accountHalf && (
          <AccountsPanel
            integrationId={connector.key}
            name={connector.name}
            integration={connector.integration}
            connections={connector.connections}
            linked={connector.linked}
            installUrl={data.githubInstallUrl}
            triggers={data.triggers}
            org={org}
            account={account}
          />
        )}
        {connector.connections.length > 0 && group && <IntegrationProducts group={group} connections={mine} />}
        {toolPanels.length > 0 && (
          <div className={accountHalf ? "space-y-5 border-t border-border-subtle pt-4" : "space-y-5"}>{toolPanels}</div>
        )}
        {connector.mcpEntry && (
          <OtherWays>
            <OtherWay
              entry={connector.mcpEntry}
              serviceName={connector.name}
              nameTaken={connector.mcpNameTaken}
              disabledReason={toolsBlocked}
              pending={actions.installing.has(connector.mcpEntry.name)}
              onSetUp={() => actions.add(connector.mcpEntry!)}
            />
          </OtherWays>
        )}
      </>
    );
  };

  const rows = (list: readonly Connector[], label: string) => (
    <ul className="divide-y divide-border-subtle overflow-hidden rounded-xl border border-border" aria-label={label}>
      {list.map((connector) => (
        <ConnectorRow
          key={connector.key}
          connector={connector}
          open={!phone && openKeys.has(connector.key)}
          opensScreen={phone}
          onToggle={() => toggle(connector.key)}
          projectName={projectName}
          projectId={project?.id}
          query={query}
        >
          {() => panel(connector)}
        </ConnectorRow>
      ))}
    </ul>
  );

  const loadFailures = (
    <>
      {accounts.error && (
        <LoadError title="Couldn’t load your accounts." detail={connectionErrorMessage(accounts.error)} onRetry={accounts.retry} />
      )}
      {data.githubError && (
        <LoadError title="Couldn’t check your GitHub account." detail="It may already be linked to your Reliant account." onRetry={data.githubError.retry} />
      )}
      {tools.error && (
        <LoadError
          title={tools.loaded ? "Couldn’t refresh your tools." : `Couldn’t load the tools for ${projectName}.`}
          detail={connectionErrorMessage(tools.error)}
          onRetry={tools.retry}
        />
      )}
    </>
  );

  const toolsNote = !project
    ? "Pick a project to see and add its tools."
    : tools.loading
      ? "Loading tools…"
      : tools.loaded && model.add.tools.length === 0
        ? "All the recommended tools are set up."
        : undefined;
  const offeredAccounts = firstVisit
    ? model.add.accounts.filter((entry) => !model.featured.some((featured) => featured.key === entry.key))
    : model.add.accounts;
  const http = data.integrations.find((integration) => integration.id === "http" && integration.methods.some((method) => method.available));

  if (detail) {
    return (
      <div className="space-y-5" data-testid="connectors-page" data-connector={detail.key}>
        <header className="flex items-center gap-2 border-b border-border-subtle pb-3">
          <button
            type="button"
            autoFocus
            onClick={screen.close}
            aria-label="Back to connectors"
            className="-ml-2 flex size-11 shrink-0 items-center justify-center rounded-md text-muted-foreground hover:bg-foreground/5 hover:text-foreground focus:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          >
            <ChevronLeft className="size-5" aria-hidden="true" />
          </button>
          <ConnectorMark icon={detail.icon} name={detail.name} custom={detail.custom} className="h-9 w-9" />
          <h1 className="min-w-0 break-words text-section text-foreground">{detail.name}</h1>
          <span className="ml-auto shrink-0">
            <StatusBadge status={detail.status} />
          </span>
        </header>
        {loadFailures}
        {panel(detail)}
        {actions.dialogs}
        {account.dialogs}
      </div>
    );
  }

  return (
    <div className="space-y-6" data-testid="connectors-page" data-onboarding="mcp-server">
      <header className="flex flex-wrap items-start justify-between gap-x-4 gap-y-3">
        <div className="min-w-0">
          <h1 className="text-title text-foreground">Connectors</h1>
          <p className="mt-1 text-ui text-muted-foreground max-sm:hidden">The accounts and tools your agents and automations can use.</p>
        </div>
        <Button
          variant="outline"
          size="sm"
          leftIcon={<Plus />}
          onClick={actions.addCustom}
          disabled={!!toolsBlocked}
          title={toolsBlocked}
          className="max-sm:hidden touch:min-h-11"
        >
          Add custom MCP server
        </Button>
      </header>

      <div className="relative">
        <Search className="pointer-events-none absolute left-3.5 top-1/2 size-4 -translate-y-1/2 text-muted-foreground" aria-hidden="true" />
        <input
          ref={searchRef}
          type="search"
          value={query}
          onChange={(event) => setQuery(event.target.value)}
          onKeyDown={(event) => {
            if (event.key === "Escape" && query) {
              event.preventDefault();
              setQuery("");
            }
          }}
          aria-label="Search your connectors and ones you can add"
          placeholder={phone ? "Search connectors" : "Search your connectors and ones you can add"}
          className="h-11 w-full rounded-lg border border-border bg-card px-10 text-ui text-foreground placeholder:text-muted-foreground focus:border-primary focus:outline-none focus-visible:ring-2 focus-visible:ring-ring [&::-webkit-search-cancel-button]:hidden"
        />
        {query && (
          <button
            type="button"
            onClick={() => {
              setQuery("");
              searchRef.current?.focus();
            }}
            aria-label="Clear search"
            className="absolute right-1.5 top-1/2 flex size-8 -translate-y-1/2 items-center justify-center rounded-md text-muted-foreground hover:bg-foreground/5 hover:text-foreground focus:outline-none focus-visible:ring-2 focus-visible:ring-ring touch:size-11"
          >
            <X className="size-4" aria-hidden="true" />
          </button>
        )}
      </div>
      <p className="sr-only" role="status" data-testid="connectors-search-news">
        {results ? (results.total === 0 ? `Nothing found for ${query.trim()}` : `${results.total} ${results.total === 1 ? "result" : "results"} for ${query.trim()}`) : ""}
      </p>

      {results ? (
        <>
          {loadFailures}
          {results.connectors.length > 0 && (
            <section className="space-y-2">
              <h2 className="text-ui font-semibold text-muted-foreground">Your connectors</h2>
              {rows(results.connectors, "Your connectors")}
            </section>
          )}
          {results.add.length + results.unavailable.length > 0 && (
            <section className="space-y-2">
              <h2 className="text-ui font-semibold text-muted-foreground">You can add</h2>
              <ul className="divide-y divide-border-subtle rounded-xl border border-border" aria-label="You can add">
                {results.add.map((entry) => (
                  <li key={entry.key} className="flex flex-wrap items-center gap-3 px-4 py-3" data-testid={`add-${entry.key}`}>
                    <ConnectorMark icon={entry.icon} name={entry.name} />
                    <div className="min-w-0 flex-1">
                      <p className="text-ui font-medium text-foreground">
                        <Highlight text={entry.name} query={query} />
                      </p>
                      <p className="text-meta text-muted-foreground">
                        <Highlight text={entry.products.length > 0 ? productsSentence(entry.products, entry.name) : entry.blurb} query={query} />
                      </p>
                    </div>
                    <MachineNeed needsMachine={entry.kind === "tool"} className="max-sm:order-last max-sm:w-full max-sm:pl-[3.25rem] sm:w-56" />
                    <EntryButton entry={entry} handlers={handlers} />
                  </li>
                ))}
                {results.unavailable.map((entry) => (
                  <li key={entry.key} className="flex items-center gap-3 px-4 py-3" data-testid={`unavailable-${entry.key}`}>
                    <ConnectorMark icon={entry.icon} name={entry.name} />
                    <div className="min-w-0 flex-1">
                      <p className="text-ui font-medium text-foreground">
                        <Highlight text={entry.name} query={query} />
                      </p>
                      <p className="text-meta text-muted-foreground">Not available on this deployment yet.</p>
                    </div>
                  </li>
                ))}
              </ul>
            </section>
          )}
          <SearchFallback
            query={query.trim()}
            empty={results.total === 0}
            onHttp={http ? () => account.connect(http) : undefined}
            onCustom={actions.addCustom}
            customBlocked={toolsBlocked}
          />
        </>
      ) : (
        <>
          <AttentionPanel
            items={model.attention}
            orgName={org?.name}
            actions={actions}
            account={account}
            onRemoved={() => listHeading.current?.focus()}
          />

          {account.orgDisabled && org && (
            <p role="status" className="rounded-xl border border-border px-4 py-3 text-ui text-muted-foreground" data-testid="org-connections-disabled">
              Adding accounts for {org.name} isn’t enabled on this deployment yet. {org.name}’s existing accounts still work and are listed here.
            </p>
          )}

          {firstVisit ? (
            <>
              {loadFailures}
              {!project && <SettingsProjectScope hint="Tools are set up per project" mark />}
              <FirstVisit featured={model.featured} handlers={handlers} />
            </>
          ) : (
            <section aria-labelledby="your-connectors-heading" className="space-y-3">
              <div className="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
                <div>
                  <h2 id="your-connectors-heading" ref={listHeading} tabIndex={-1} className="text-section text-foreground focus:outline-none">
                    Your connectors{" "}
                    {model.connectors.length > 0 && <span className="font-normal text-muted-foreground max-sm:hidden">{model.connectors.length}</span>}
                  </h2>
                  <p className="text-meta text-muted-foreground max-sm:hidden">Accounts are the same in every project. Tools can differ.</p>
                </div>
                <SettingsProjectScope hint="Which project’s tools are listed. Your accounts stay the same." mark />
              </div>
              {loadFailures}
              {(tools.refreshing || (tools.loading && model.connectors.length > 0)) && (
                <p role="status" className="text-meta text-muted-foreground">
                  {tools.loading ? "Loading tools…" : "Refreshing server status…"}
                </p>
              )}
              {model.connectors.length > 0 ? (
                rows(model.connectors, "Your connectors")
              ) : accounts.loading || tools.loading ? (
                <p role="status" aria-busy="true" className="rounded-xl border border-border px-4 py-6 text-ui text-muted-foreground">
                  Loading your connectors…
                </p>
              ) : null}
              {accounts.loading && model.connectors.length > 0 && (
                <p role="status" className="text-meta text-muted-foreground">
                  Loading accounts…
                </p>
              )}
            </section>
          )}

          <AddConnectors
            heading={firstVisit ? "More connectors" : "Add a connector"}
            accounts={offeredAccounts}
            tools={model.add.tools}
            toolsNote={toolsNote}
            handlers={handlers}
            shareWith={org?.canAdminister && !account.orgDisabled ? org.name : undefined}
            projectName={project?.name}
            ownServerCard={firstVisit}
          />
        </>
      )}

      {otherWaysOf?.mcpEntry && (
        <Modal open onClose={() => setOtherWaysOf(null)} size="md" title={`Other ways to connect ${otherWaysOf.name}`}>
          <OtherWay
            entry={otherWaysOf.mcpEntry}
            serviceName={otherWaysOf.name}
            nameTaken={otherWaysOf.mcpNameTaken}
            disabledReason={toolsBlocked}
            pending={actions.installing.has(otherWaysOf.mcpEntry.name)}
            onSetUp={() => {
              actions.add(otherWaysOf.mcpEntry!);
              setOtherWaysOf(null);
            }}
          />
        </Modal>
      )}
      {actions.dialogs}
      {account.dialogs}
    </div>
  );
}

/** The connector a phone shows as its own screen: `?connector=<key>`. */
function useConnectorScreen() {
  const navigate = useNavigate();
  const router = useRouter();
  const search = useSearch({ strict: false }) as Record<string, unknown>;
  const key = typeof search.connector === "string" ? search.connector : undefined;
  // Whether this page pushed the screen, so closing it can go back.
  const pushed = useRef(false);
  const to = (connector: string | undefined, replace: boolean) =>
    void navigate({ to: ".", search: (prev: Record<string, unknown>) => ({ ...prev, connector }), replace } as never);
  return {
    key,
    open: (next: string) => {
      pushed.current = true;
      to(next, false);
    },
    close: () => {
      if (pushed.current) {
        pushed.current = false;
        router.history.back();
        return;
      }
      to(undefined, true);
    },
  };
}

/**
 * A web provider's sign-in comes back here with `?connection=<id>`
 * (ConnectionOAuthCallback): open that account's row and say so. Linking
 * GitHub to the Reliant account comes back with `?github_connected=true` or
 * `?github_error=…` (control-plane's redirect). Either way the parameters are
 * then dropped, so a refresh does not say it again.
 */
function useOAuthReturn(connectors: readonly Connector[], open: (key: string) => void) {
  const navigate = useNavigate();
  const search = useSearch({ strict: false }) as Record<string, unknown>;
  const returned = typeof search.connection === "string" ? search.connection : undefined;
  const shown = useRef<string | null>(null);
  const githubConnected = !!search.github_connected;
  const githubError = typeof search.github_error === "string" ? search.github_error : undefined;
  const githubMessage = typeof search.github_error_msg === "string" ? search.github_error_msg : undefined;

  useEffect(() => {
    if (!githubConnected && !githubError) return;
    if (githubError) toast.error("GitHub could not be linked", { id: "github-link", description: githubMessage });
    else toast.success("GitHub is connected", { id: "github-link" });
    void navigate({
      to: ".",
      search: (prev: Record<string, unknown>) => ({ ...prev, github_connected: undefined, github_error: undefined, github_error_msg: undefined }),
      replace: true,
    } as never);
  }, [githubConnected, githubError, githubMessage, navigate]);

  useEffect(() => {
    if (!returned || shown.current === returned) return;
    const connector = connectors.find((c) => c.connections.some((connection) => connection.id === returned));
    if (!connector) return;
    shown.current = returned;
    open(connector.key);
    toast.success(`${connector.name} is connected`);
    requestAnimationFrame(() => document.querySelector(`[data-testid="connector-${connector.key}"]`)?.scrollIntoView?.({ block: "nearest" }));
    void navigate({ to: ".", search: (prev: Record<string, unknown>) => ({ ...prev, connection: undefined }), replace: true } as never);
  }, [returned, connectors, open, navigate]);
}

function LoadError({ title, detail, onRetry }: { title: string; detail: string; onRetry: () => void }) {
  return (
    <div role="alert" className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-destructive/30 px-4 py-3">
      <div className="min-w-0">
        <p className="text-ui font-medium text-foreground">{title}</p>
        <p className="break-words text-meta text-muted-foreground">{detail}</p>
      </div>
      <Button variant="outline" size="sm" onClick={onRetry} className="touch:min-h-11">
        Try again
      </Button>
    </div>
  );
}

function SearchFallback({
  query,
  empty,
  onHttp,
  onCustom,
  customBlocked,
}: {
  query: string;
  empty: boolean;
  /** Unset where this deployment offers no HTTP account. */
  onHttp?: () => void;
  onCustom: () => void;
  customBlocked?: string;
}) {
  const buttons = (
    <div className="flex flex-wrap gap-3">
      {onHttp && (
        <Button variant="outline" size="sm" onClick={onHttp} className="touch:min-h-11">
          Connect HTTP
        </Button>
      )}
      <Button variant="outline" size="sm" onClick={onCustom} disabled={!!customBlocked} title={customBlocked} className="touch:min-h-11">
        Add custom MCP server
      </Button>
    </div>
  );
  if (empty) {
    return (
      <div className="flex flex-col items-center gap-3 rounded-xl border border-border px-6 py-8 text-center">
        <p className="text-ui font-semibold text-foreground">Nothing found for “{query}”</p>
        <p className="text-ui text-muted-foreground">
          {onHttp ? "If it has a web API, connect it with HTTP. " : ""}If it has an MCP server, add that.
        </p>
        {buttons}
      </div>
    );
  }
  return (
    <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-dashed border-border px-5 py-4">
      <div>
        <p className="text-ui font-medium text-foreground">Not what you were looking for?</p>
        <p className="text-meta text-muted-foreground">
          {onHttp ? "Use HTTP for any web API, or add your own MCP server." : "Add your own MCP server."}
        </p>
      </div>
      {buttons}
    </div>
  );
}
