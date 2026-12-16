// Copyright (c) 2026 Reliant Labs

/**
 * Observability › Runbooks as console routes:
 *
 *   /forge/p/:project/observability/runbooks           the index (RunbooksIndex)
 *   /forge/p/:project/observability/runbooks?alert=<rule id>&env=<env>
 *                                                     one alert's pages: an alert's runbook_url
 *   /forge/p/:project/observability/runbooks/<name>    one page (RunbookView); `?rev=` an earlier revision
 *
 * This file only adapts the console to the views: the project, the scope and
 * every href from the console context, the org from the area's resolver, and
 * the URL's search state. The views know nothing about routing, which is
 * what lets the tests mount them on a fake RunbooksService.
 */

import { useCallback, useMemo, useState } from "react";
import { useNavigate, useSearch } from "@tanstack/react-router";

import { useObservabilityOrg } from "@/hooks/observability-queries";
import { chatPath } from "@/lib/paths";

import { AppPickerField, MemberConsole, useDefaultMember } from "../../Console/consoleAppSet";
import { useForgeConsole } from "../../Console/consoleContext";
import { useObsReadOnly } from "../obsReadOnly";
import { Header, Page } from "../../Console/consolePageFrame";
import { PAGE_SUBTITLES } from "../../Console/consoleCrumbs";
import { RunbookEditor } from "./RunbookEditor";
import type { RunbookHrefs } from "./RunbookBits";
import { RunbooksIndex } from "./RunbooksIndex";
import { newPageTemplate, pickRunbooksSearch, type RunbooksSearch } from "./runbookModel";
import { RunbookView } from "./RunbookView";

/** Every link a Runbooks view makes, as the console's own paths, carrying the scope. */
export function useRunbookHrefs(): RunbookHrefs {
  const { href } = useForgeConsole();
  return useMemo(
    () => ({
      // Over a set of apps a page opens in the member it is of (hooks/appSet.tsx).
      page: (name: string, app?: string) => href({ kind: "runbook", name }, {}, app),
      issue: (issue: string) => href({ kind: "obs-view", view: "errors" }, { issue }),
      trace: (trace: string) => href({ kind: "obs-view", view: "traces" }, { trace }),
      chat: (chatId: string) => chatPath(chatId),
    }),
    [href]
  );
}

function useRunbookScope() {
  const { forgeProject } = useForgeConsole();
  const org = useObservabilityOrg();
  return useMemo(() => ({ orgId: org.orgId, projectId: forgeProject }), [org.orgId, forgeProject]);
}

export function RunbooksPage() {
  const { env } = useForgeConsole();
  const scope = useRunbookScope();
  const hrefs = useRunbookHrefs();
  const raw = useSearch({ strict: false }) as Record<string, unknown>;
  const search = useMemo(() => pickRunbooksSearch(raw), [raw]);
  const navigate = useNavigate();
  const [creating, setCreating] = useState(false);
  const { readOnly } = useObsReadOnly();
  // Over a set of apps a new page is one member's: the form asks which (AppPickerField), and saves as that app's console.
  const { forgeProject } = useForgeConsole();
  const defaultApp = useDefaultMember(forgeProject);
  const [pickedApp, setPickedApp] = useState<string | null>(null);
  const app = pickedApp ?? defaultApp;
  const onSearch = useCallback(
    (next: RunbooksSearch) =>
      void navigate({
        to: ".",
        // Only the scope survives from the old search: every filter is the new view's.
        search: (prev: Record<string, unknown>) => ({ env: prev.env as string | undefined, ...next }),
        replace: true,
      } as never),
    [navigate]
  );
  return (
    <Page testId="console-runbooks">
      <Header title="Runbooks" subtitle={PAGE_SUBTITLES.runbooks} />
      {creating ? (
        <div className="space-y-4 rounded-xl border border-border bg-surface p-4" data-testid="runbooks-create">
          <AppPickerField value={app} onChange={setPickedApp} />
          <MemberConsole app={app}>
            <RunbookEditor
              scope={app === scope.projectId ? scope : { ...scope, projectId: app }}
              initialContent={newPageTemplate()}
              baseRevisionId=""
              onCancel={() => setCreating(false)}
              onSaved={(page) => void navigate({ href: hrefs.page(page.name, app === forgeProject ? undefined : app) })}
            />
          </MemberConsole>
        </div>
      ) : (
        <RunbooksIndex scope={scope} env={env} search={search} onSearch={onSearch} hrefs={hrefs} onNew={readOnly ? undefined : () => setCreating(true)} />
      )}
    </Page>
  );
}

export function RunbookPage() {
  const { page, href } = useForgeConsole();
  const scope = useRunbookScope();
  const hrefs = useRunbookHrefs();
  const raw = useSearch({ strict: false }) as Record<string, unknown>;
  const revisionId = typeof raw.rev === "string" && raw.rev ? raw.rev : undefined;
  const navigate = useNavigate();
  const index = href({ kind: "runbooks" });
  // The splat route (`runbooks/$`) also matches the index itself, with an empty name: that is the index.
  if (page.kind === "runbooks") return <RunbooksPage />;
  if (page.kind !== "runbook") return null;
  return (
    <Page testId="console-runbook">
      <RunbookView
        scope={scope}
        name={page.name}
        revisionId={revisionId}
        hrefs={hrefs}
        onRevision={(rev) =>
          void navigate({ to: ".", search: (prev: Record<string, unknown>) => ({ env: prev.env as string | undefined, rev }), replace: true } as never)
        }
        onBack={() => void navigate({ href: index })}
        onArchived={() => void navigate({ href: index })}
      />
    </Page>
  );
}
