// Copyright (c) 2026 Reliant Labs

/**
 * Which app an item of a blended page is from (dev-docs/design/group-console.md):
 * the app's mark and name. The one way a row, a card or a figure on a page
 * across several apps names its app. No border and no fill: a tag is a label
 * (`text-meta`), not a button, and the mark's colour (Layout/ProjectMark.tsx)
 * is what tells the apps apart. With `href` it is a link to that app ALONE
 * (the shell's several scope leaves the URL: ./oneApp.tsx), whose name
 * underlines on hover; without, a label.
 */

import { cn } from "@/lib/utils";

import { ProjectMark } from "../../../Layout/ProjectMark";
import type { SeveralApp } from "../severalProjects";
import { OneAppLink } from "./oneApp";

export function AppTag({ app, href, className }: { app: Pick<SeveralApp, "name" | "app"> & Partial<Pick<SeveralApp, "key">>; href?: string; className?: string }) {
  const cls = cn(
    "group/app-tag inline-flex max-w-48 shrink-0 items-center gap-1.5 text-meta text-ink-muted",
    href && "no-color rounded-md hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
    className,
  );
  const body = (
    <>
      <ProjectMark name={app.name} id={app.key} />
      <span className={cn("min-w-0 truncate", href && "group-hover/app-tag:underline")}>{app.name}</span>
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
