// Copyright (c) 2026 Reliant Labs

/**
 * How it was built, as a page of the real shell (`/how-it-was-built`,
 * DEMO_BUILT_PATH, the nav's "How it was built"): the recorded forge run that
 * wrote the sample app's code and what it generated (Forge/Demo/howBuilt,
 * recorded by scripts/demo/capture-forge-scaffold.sh). Demo-only: the route
 * exists in every build, but only the demo layer has a page for it.
 *
 * The tour's last step anchors here: the page is `[data-tour='page-built']`,
 * its nav row `[data-tour='nav-built']`.
 */

import { HowThisAppWasBuilt } from "@/components/Forge/Demo/howBuilt";
import { PageMain, ShellPageHeader } from "@/components/Layout/shell/shellFrame";

export function DemoBuiltPage() {
  return (
    <div className="flex h-full min-h-0 w-full flex-col" data-testid="demo-built-page" data-tour="page-built">
      <ShellPageHeader>
        <span className="truncate text-ui font-medium text-foreground">How it was built</span>
      </ShellPageHeader>
      <PageMain className="min-h-0 flex-1 overflow-y-auto px-8 pb-12 pt-6 max-md:px-4 max-md:pt-4">
        <div className="forge-ui mx-auto flex w-full max-w-[var(--page-max)] flex-col gap-6">
          <h1 className="text-title text-foreground">How the sample app was built</h1>
          <HowThisAppWasBuilt autoPlay={false} />
        </div>
      </PageMain>
    </div>
  );
}

export default DemoBuiltPage;
