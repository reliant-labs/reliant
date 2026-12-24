// Copyright (c) 2026 Reliant Labs

/**
 * The brand at the top of the one shell's nav (REL-46, owner's option A,
 * 2026-12-23). It is drawn ONCE, in one of two places:
 *
 *   macOS app, windowed:   ● ● ●  [mark] Reliant        ☰    the title strip (shell/AppShell.tsx)
 *                          [A] Org / [■] Scope ⇕
 *
 *   everywhere else:       [mark] [A] Org / [■] Scope ⇕     the scope row (ProjectSwitcher.tsx)
 *
 * Only the macOS app has a strip beside its window buttons; Windows, Linux,
 * the browser, the phone's drawer and a Mac in full screen do not, so there
 * the mark alone stands before the org. With no org the row's org half is the
 * mark already (ShellScopeHeaderRow's fallback), so the strip stays empty then.
 * The page header draws its own mark only while the nav is collapsed
 * (Layout/Header.tsx), when this one is off screen and inert.
 *
 * Neither is a link or a stop in keyboard order: the strip moves the window,
 * and the row's mark names the product once, as an image.
 */

import { useActiveOrg } from "@/hooks/useOrgs";
import { isForgeShell } from "@/lib/shell";
import { cn } from "@/lib/utils";

import { RELIANT_CLOUD, ReliantCloudMark } from "../../ForgeShell/ReliantCloudBrand";
import { BrandMark } from "../../icons/BrandMark";
import { useShellFrame } from "../shell/shellFrame";

/**
 * The brand's mark at the nav's top: Reliant Cloud's in the forge shell (and the demo),
 * Reliant's everywhere else. One shell, two brands (U6): only the mark moves. Decorative:
 * its host names the product.
 */
export function ShellBrandMark() {
  return isForgeShell() ? <ReliantCloudMark className="size-5" /> : <BrandMark className="size-5 shrink-0" />;
}

/** The product's name beside the mark. */
export function shellBrandName(): string {
  return isForgeShell() ? RELIANT_CLOUD : "Reliant";
}

/** Where the nav draws the brand: the macOS title strip, or before the org in the scope row. */
export type ShellBrandSpot = "title-strip" | "scope-row";

/**
 * The one rule both spots read, so the brand is never drawn twice. The strip
 * only while the frame has one (ShellFrame `titleStrip`) and an org is active:
 * with none, the scope row's org half is the mark.
 */
export function useShellBrandSpot(): ShellBrandSpot {
  const { titleStrip = false } = useShellFrame();
  const { active } = useActiveOrg();
  return titleStrip && active ? "title-strip" : "scope-row";
}

/** The mark standing alone (the scope row): an image named for the product. */
export function ShellBrandLogo({ className, "data-testid": testId }: { className?: string; "data-testid"?: string }) {
  return (
    <span role="img" aria-label={shellBrandName()} className={cn("flex shrink-0 items-center", className)} data-testid={testId}>
      <ShellBrandMark />
    </span>
  );
}

/**
 * The mark and the name (the macOS title strip). Drawn, not interactive: it
 * sits in the strip's drag region, so a drag on it moves the window and a
 * double-click zooms it, as anywhere on the strip. Nothing while the brand's
 * spot is the scope row.
 */
export function ShellTitleBrand() {
  if (useShellBrandSpot() !== "title-strip") return null;
  return (
    <span className="flex min-w-0 items-center gap-2 overflow-hidden" data-testid="shell-title-brand">
      <ShellBrandMark />
      <span className="min-w-0 truncate text-ui font-semibold text-foreground">{shellBrandName()}</span>
    </span>
  );
}
