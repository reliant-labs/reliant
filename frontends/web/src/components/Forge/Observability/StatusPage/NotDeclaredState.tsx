// Copyright (c) 2026 Reliant Labs

/**
 * An environment with no status page (StatusService: NotFound
 * "status_page_not_declared"). A page is opt-in (forge
 * docs/proposals/status-page.md §1, §3): the env's KCL declares it, naming
 * which uptime checks make up each public component, and it appears here once
 * a release carrying that declaration runs in the env. Declaring it does not
 * publish anything.
 */

import { Activity } from "lucide-react";

import Card from "@/components/forge-ui/card";
import Link from "@/components/forge-ui/link";

/** forge.StatusPage as the proposal (§3) and forge's KCL schema document it. */
export function statusPageSnippet(): string {
  return `status_page = forge.StatusPage {
    title = "Acme status"
    links = [forge.StatusLink {label = "Support", url = "https://acme.com/help"}]
    components = [
        forge.StatusComponent {name = "Website", checks = ["web"]}
        forge.StatusComponent {name = "API", checks = ["api-ready", "route-billing"], description = "REST and webhooks"}
    ]
}`;
}

export function NotDeclaredState({ envName, dashboardsHref }: { envName: string; dashboardsHref: string }) {
  return (
    <Card padding="lg" data-testid="status-not-declared">
      <div className="flex items-start gap-3">
        <div className="flex h-10 w-10 shrink-0 items-center justify-center rounded-xl border border-border text-ink-muted">
          <Activity className="h-5 w-5" aria-hidden="true" />
        </div>
        <div className="min-w-0 space-y-3">
          <div className="space-y-1">
            <h2 className="text-section text-ink">{envName} has no status page</h2>
            <p className="text-ui text-ink-muted">
              A status page is opt-in. Declare one in <code className="font-mono text-ink">deploy/kcl/{envName}/main.k</code>, naming which of the environment's uptime checks
              make up each component your users see, and deploy. Once the release carrying it runs in {envName}, its components and incidents appear here. Declaring a page
              publishes nothing.
            </p>
          </div>
          <pre className="overflow-x-auto rounded-xl border border-border/60 bg-surface-sunken p-3 font-mono text-code text-ink" data-testid="status-snippet">
            {statusPageSnippet()}
          </pre>
          <p className="text-meta text-ink-muted">
            Each <code className="font-mono">checks</code> entry names an uptime check of this environment: the ones forge derives for each frontend, workload and route,
            and any you declare in <code className="font-mono">forge.Uptime</code>. Your checks are measured either way: see the Uptime dashboard under{" "}
            <Link href={dashboardsHref} className="text-primary-ink underline-offset-2 hover:underline">
              Dashboards
            </Link>
            .
          </p>
        </div>
      </div>
    </Card>
  );
}
