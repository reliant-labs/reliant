/**
 * Link — the navigation primitive every other forge library component routes
 * through (SidebarLayout nav items, PageHeader actions/breadcrumbs, ...).
 *
 * This is the TANSTACK-ROUTER-AWARE version. Forge ships a framework-neutral
 * plain-anchor fallback and documents this file as the seam a host app
 * overwrites — see the note in forge's own `link` entry: "forge scaffolds
 * overwrite it with a next/link or tanstack-router aware version so internal
 * navigation is client-side". Reliant's app IS tanstack-router, so without
 * this every sidebar click would be a full page reload: a browser navigation
 * tears down the router, the query cache and the zustand stores, which on a
 * forge route means re-running the whole project-resolution ladder and a
 * visible white flash between two screens of the same surface.
 *
 * Internal hrefs are split into path + search here because tanstack's
 * `navigate` takes them as separate arguments, and the forge components'
 * `href` prop is a single string by design (it is the framework-neutral
 * shape). The forge surface carries `project` and `env` in the query string,
 * so dropping the search half would silently lose the project on every nav.
 *
 * External URLs (http(s)://, mailto:, tel:) always render a plain <a> — they
 * are not the router's business, and handing one to `navigate` would try to
 * match it against the route tree and fail.
 */

import React, { createContext, startTransition, useContext, type ReactNode } from "react";
import { useNavigate } from "@tanstack/react-router";

const EXTERNAL_HREF = /^(?:[a-z][a-z0-9+.-]*:)?\/\//i;

/** True for absolute/external URLs that must bypass client routing. */
export function isExternalHref(href: string): boolean {
  return (
    EXTERNAL_HREF.test(href) ||
    href.startsWith("mailto:") ||
    href.startsWith("tel:")
  );
}

export type LinkProps = React.AnchorHTMLAttributes<HTMLAnchorElement> & {
  href: string;
  /**
   * Search keys this link's navigation drops. The root route retains some
   * keys on every navigation that does not name them (the shell's scope,
   * `?tour=`); a link names these as undefined so they leave the URL.
   * Default: the nearest LinkDropsSearch's keys, else none.
   */
  dropSearch?: readonly string[];
};

const NO_KEYS: readonly string[] = [];
const DropsSearchContext = createContext<readonly string[]>(NO_KEYS);

/** Every Link inside drops `keys` from the search it navigates to (a link's own `dropSearch` wins). */
export function LinkDropsSearch({ keys, children }: { keys: readonly string[]; children: ReactNode }) {
  return <DropsSearchContext.Provider value={keys}>{children}</DropsSearchContext.Provider>;
}

/** The search a Link to `href` navigates with: the href's own query, and `drop` named as undefined. */
export function linkTarget(href: string, drop: readonly string[] = NO_KEYS): { to: string; search: Record<string, string | undefined> } {
  const [pathname, queryString] = href.split("?");
  const search: Record<string, string | undefined> = Object.fromEntries(drop.map((key) => [key, undefined]));
  if (queryString) Object.assign(search, Object.fromEntries(new URLSearchParams(queryString)));
  return { to: pathname ?? href, search };
}

export default function Link({ href, children, onClick, className, dropSearch, ...rest }: LinkProps) {
  const navigate = useNavigate();
  const inherited = useContext(DropsSearchContext);
  const drop = dropSearch ?? inherited;
  // `no-color` opts every forge-ui link out of index.css's global
  // `a:not(.no-color)` accent rule. That rule sits in the utilities layer
  // with a higher specificity than a utility class, so without this a
  // breadcrumb's inherited muted ink, or a link's own `text-ink`, renders in
  // the accent — which marks the primary action, focus and selection only
  // . forge-ui components set their link colours themselves.
  const classes = className ? `no-color ${className}` : "no-color";

  if (isExternalHref(href)) {
    return (
      <a href={href} onClick={onClick} className={classes} {...rest}>
        {children}
      </a>
    );
  }

  const handleClick = (event: React.MouseEvent<HTMLAnchorElement>) => {
    onClick?.(event);
    if (event.defaultPrevented) return;

    // Let the browser handle the modifier gestures that mean "somewhere other
    // than here" — new tab, new window, download. Intercepting those is the
    // classic SPA-link bug: middle-click silently does nothing.
    if (
      event.button !== 0 ||
      event.metaKey ||
      event.ctrlKey ||
      event.shiftKey ||
      event.altKey
    ) {
      return;
    }

    event.preventDefault();
    const target = linkTarget(href, drop);
    // A transition: the page the link opens renders as non-urgent work, so
    // the tap itself (a pressed state, a closing drawer) is not held behind it.
    startTransition(() => {
      void navigate(target);
    });
  };

  return (
    <a href={href} onClick={handleClick} className={classes} {...rest}>
      {children}
    </a>
  );
}
