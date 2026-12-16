// Copyright (c) 2026 Reliant Labs

/**
 * Which app an item of a blended page is from (dev-docs/design/group-console.md):
 * the app's mark and name as one small chip. The one way a row, a card or a
 * figure on a page across several apps names its app. With `href` it is a link
 * to that app ALONE (the shell's several scope leaves the URL: ./oneApp.tsx);
 * without, a label.
 */

import { cn } from "@/lib/utils";

import { ProjectMark } from "../../../Layout/ProjectMark";
import type { SeveralApp } from "../severalProjects";
import { OneAppLink } from "./oneApp";

export function AppTag({ app, href, className }: { app: Pick<SeveralApp, "name" | "app">; href?: string; className?: string }) {
  const cls = cn(
    "inline-flex h-6 max-w-48 shrink-0 items-center gap-1.5 rounded-md border border-border-subtle px-1.5 text-meta text-ink-muted",
    href && "no-color hover:bg-ink/5 hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
    className,
  );
  const body = (
    <>
      <ProjectMark name={app.name} />
      <span className="min-w-0 truncate">{app.name}</span>
    </>
  );
  if (href) {
    return (
      <OneAppLink href={href} className={cls} title={`Open ${app.name}`} data-testid={`app-tag-${app.app}`}>
        {body}
      </OneAppLink>
    );
  }
  return (
    <span className={cls} title={app.name} data-testid={`app-tag-${app.app}`}>
      {body}
    </span>
  );
}
