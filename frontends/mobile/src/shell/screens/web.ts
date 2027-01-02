export const WEB = "https://app.reliantlabs.io";

/** A console page in the chosen organization; the home page without one. */
export function webOrgUrl(orgId: string | undefined, path: string): string {
  return orgId && /^[a-zA-Z0-9_-]+$/.test(orgId) ? `${WEB}/o/${orgId}${path}` : WEB;
}
