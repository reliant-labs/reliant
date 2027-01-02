// Rewrites links from outside the app before the router sees them.
//
// `/settings` is web's Settings page. Here its place is the More tab, which
// links to it. Rewriting the link, rather than redirecting from a route, keeps
// one that arrives while the app is open from stacking a second workspace.
export function redirectSystemPath({ path }: { path: string; initial: boolean }): string {
  return /^(com\.reliant\.mobile:\/*|\/*)settings([/?#]|$)/.test(path) ? "/more" : path;
}
