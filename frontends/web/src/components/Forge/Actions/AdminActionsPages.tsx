// Copyright (c) 2026 Reliant Labs

/**
 * Admin actions as console routes:
 *
 *   /forge/p/:project/actions                      the scoped environment's runs waiting for approval
 *                                                  (AdminApprovalsSection) and its actions (AdminActionsList)
 *   /forge/p/:project/actions?view=runs[&status=]  its runs (AdminRunsList), narrowed by status
 *   /forge/p/:project/actions/<pkg.Service.Method> one action: its form, result and runs (AdminActionPanel)
 *
 * An action runs against ONE environment: the top bar's scope. All
 * environments asks for one; a local or unrecorded environment says why it
 * has no actions here. This file only adapts the console to the views (the
 * scope, the hrefs, the URL's search state); the views know nothing about
 * routing, which is what lets the tests mount them on a fake
 * AdminActionsService.
 */

import { useMemo, type ReactNode } from "react";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { Layers, SquareTerminal } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Link from "@/components/forge-ui/link";
import Tabs from "@/components/forge-ui/tabs";
import type { AdminRunStatus } from "@/services/controlPlane/adminActions/adminActionsTypes";

import { useForgeConsole } from "../Console/consoleContext";
import { Header, Page, RosterLoading } from "../Console/consolePageFrame";
import { PAGE_SUBTITLES } from "../Console/consoleCrumbs";
import { ENV_ALL } from "../Console/envScope";
import { StateFrame } from "../Observability/ObsStates";
import type { AdminActionHrefs } from "./AdminActionBits";
import { AdminActionPanel } from "./AdminActionPanel";
import { AdminActionsList, type AdminEnv } from "./AdminActionsList";
import { AdminApprovalsSection } from "./AdminApprovalsSection";
import { AdminRunsList } from "./AdminRunsList";

interface AdminActionsSearch {
  view?: "runs";
  status?: AdminRunStatus;
}

function useAdminActionHrefs(): AdminActionHrefs {
  const { href } = useForgeConsole();
  return useMemo(
    () => ({
      list: () => href({ kind: "admin-actions" }),
      runs: () => href({ kind: "admin-actions" }, { view: "runs" }),
      action: (procedure: string) => href({ kind: "admin-action", procedure }),
    }),
    [href]
  );
}

/**
 * The scoped environment, when actions can be listed for it; otherwise the
 * page body that says why not (All environments, local, unrecorded).
 */
function useScopedAdminEnv(): { env: AdminEnv | null; blocker: ReactNode } {
  const { env, roster, setEnv, href } = useForgeConsole();
  if (roster.isLoading || roster.resolvingName) return { env: null, blocker: <RosterLoading /> };
  const recorded = roster.envs.filter((candidate) => !!candidate.live && candidate.live.kind !== "local" && candidate.live.kind !== "preview");
  if (env === ENV_ALL) {
    return {
      env: null,
      blocker: (
        <StateFrame
          icon={<Layers className="h-4 w-4" />}
          title="Choose an environment"
          testId="admin-actions-choose-env"
          actions={recorded.map((candidate) => (
            <Button key={candidate.name} variant="outline" size="sm" onClick={() => setEnv(candidate.name)} data-testid={`admin-actions-env-${candidate.name}`}>
              {candidate.name}
            </Button>
          ))}
        >
          <p>An action runs against one environment&apos;s running release. Pick one here or in the top bar.</p>
        </StateFrame>
      ),
    };
  }
  const scoped = roster.envs.find((candidate) => candidate.name === env) ?? null;
  if (!scoped?.live || scoped.live.kind === "local") {
    return {
      env: null,
      blocker: (
        <StateFrame icon={<SquareTerminal className="h-4 w-4" />} title={`Reliant can't run actions in ${env}`} testId="admin-actions-env-unrecorded">
          <p>
            {!scoped ? (
              <>There is no environment named {env} in this project.</>
            ) : scoped.lifecycle === "local" || scoped.live?.kind === "local" ? (
              <>{env} runs on your machine (forge env up): call its rpcs there directly.</>
            ) : (
              <>
                Actions run through an environment&apos;s record here. Deploy{" "}
                <Link className="font-medium text-ink underline-offset-2 hover:underline" href={href({ kind: "environment", env })}>
                  {env}
                </Link>{" "}
                through Reliant to register it.
              </>
            )}
          </p>
        </StateFrame>
      ),
    };
  }
  return { env: { id: scoped.live.id, name: scoped.name }, blocker: null };
}

function useAdminActionsSearch(): [AdminActionsSearch, (next: AdminActionsSearch) => void] {
  const raw = useSearch({ strict: false }) as Record<string, unknown>;
  const navigate = useNavigate();
  const search: AdminActionsSearch = {
    view: raw.view === "runs" ? "runs" : undefined,
    status: typeof raw.status === "string" ? (raw.status as AdminRunStatus) : undefined,
  };
  const set = (next: AdminActionsSearch) =>
    void navigate({
      to: ".",
      // Only the scope survives from the old search.
      search: (prev: Record<string, unknown>) => ({ env: prev.env as string | undefined, ...next }),
      replace: true,
    } as never);
  return [search, set];
}

export function AdminActionsPage() {
  const hrefs = useAdminActionHrefs();
  const { env, blocker } = useScopedAdminEnv();
  const [search, setSearch] = useAdminActionsSearch();
  const tab = search.view === "runs" ? "runs" : "actions";
  return (
    <Page testId="console-admin-actions">
      <Header title="Admin actions" subtitle={PAGE_SUBTITLES["admin-actions"]} />
      {blocker ?? (
        <>
          <Tabs
            tabs={[
              { id: "actions", label: "Actions" },
              { id: "runs", label: "Runs" },
            ]}
            activeTab={tab}
            ariaLabel="Admin actions"
            onChange={(id) => setSearch(id === "runs" ? { view: "runs" } : {})}
          />
          {env && tab === "actions" && (
            <>
              <AdminApprovalsSection env={env} />
              <AdminActionsList env={env} hrefs={hrefs} />
            </>
          )}
          {env && tab === "runs" && (
            <AdminRunsList env={env} hrefs={hrefs} status={search.status} onStatus={(status) => setSearch({ view: "runs", ...(status ? { status } : {}) })} />
          )}
        </>
      )}
    </Page>
  );
}

export function AdminActionPage() {
  const { page } = useForgeConsole();
  const hrefs = useAdminActionHrefs();
  const { env, blocker } = useScopedAdminEnv();
  if (page.kind !== "admin-action") return null;
  return (
    <Page testId="console-admin-action">
      {blocker ?? (env && <AdminActionPanel key={`${env.id}${page.procedure}`} env={env} procedure={page.procedure} hrefs={hrefs} />)}
    </Page>
  );
}
