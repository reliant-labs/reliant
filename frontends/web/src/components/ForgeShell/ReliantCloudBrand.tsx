// Copyright (c) 2025 Reliant Labs

/**
 * The console's brand: Reliant Cloud (owner, 2026-12-17). The console
 * (hosting, observability, releases) is what reliantlabs.io sells as Reliant
 * Cloud; "Forge" names only the open-source framework and CLI, and the app's
 * own shell stays "Reliant" (icons/BrandMark). Used where the forge shell
 * (lib/shell.ts isForgeShell) shows its brand: the nav's top row, the
 * console's home link and the auth cards (AuthLayout.AuthHeader).
 *
 * The artwork is the site's, copied verbatim from landing-page
 * `public/assets/` into `assets/brand/`: the mark and the on-dark lockup. The
 * on-light lockup is the same file with the white "Reliant" wordmark set in
 * the light scheme's ink (`--foreground`, #1c1c22); nothing is redrawn.
 */

import { cn } from "@/lib/utils";

import lockupOnDark from "@/assets/brand/reliant-cloud-lockup-on-dark.svg";
import lockupOnLight from "@/assets/brand/reliant-cloud-lockup-on-light.svg";
import mark from "@/assets/brand/reliant-cloud-mark.svg";

export const RELIANT_CLOUD = "Reliant Cloud";

/** The mark alone. Decorative: the product's name is always beside it, or on the control that holds it. */
export function ReliantCloudMark({ className }: { className?: string }) {
  return <img src={mark} alt="" aria-hidden="true" draggable={false} className={cn("shrink-0 object-contain", className ?? "h-7 w-7")} />;
}

/** The console's home link: the mark, leading to every app (the forge shell has nothing to close back to). */
export function ReliantCloudHomeLink({ href }: { href: string }) {
  return (
    <a href={href} aria-label={`${RELIANT_CLOUD}: all apps`} className="rounded-md p-0.5" data-testid="forge-shell-home">
      <ReliantCloudMark className="h-6 w-6" />
    </a>
  );
}

/**
 * The brand: `sm` is the mark beside "Reliant Cloud" in the app's face (the
 * nav's top row), `lg` the site's lockup (the auth cards), in its on-light
 * or on-dark file by the `.dark` class. `lg` is hidden from assistive
 * technology: its host names the product in text beside it.
 */
export function ReliantCloudBrand({ size = "sm", className }: { size?: "sm" | "lg"; className?: string }) {
  if (size === "lg") {
    return (
      // Drawn, not read: the card's heading names the product (AuthHeader).
      <span className={cn("flex items-center", className)} data-testid="reliant-cloud-brand" aria-hidden="true">
        <img src={lockupOnLight} alt="" aria-hidden="true" draggable={false} className="h-8 w-auto dark:hidden" />
        <img src={lockupOnDark} alt="" aria-hidden="true" draggable={false} className="hidden h-8 w-auto dark:block" />
      </span>
    );
  }
  return (
    <span className={cn("flex min-w-0 items-center gap-2", className)} data-testid="reliant-cloud-brand">
      <ReliantCloudMark className="size-5" />
      <span className="min-w-0 truncate text-ui font-semibold text-foreground">{RELIANT_CLOUD}</span>
    </span>
  );
}
