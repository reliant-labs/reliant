// Where a forge sign-in screen goes once the person is signed in.
//
// A full navigation, not a router navigate, the same call forge's scaffold
// makes: every provider and cache then starts again with the session already
// in place (authStore.initialize reads /auth/session). Its own module so a
// test can replace it without redefining window.location.
//
// Finishing a sign-in on the forge host's return page while CANONICAL_APP_HOST
// is set and the session is the shared cookie, it lands on the canonical host
// instead (lib/canonicalHop.ts).
import { canonicalHop } from '@/lib/canonicalHop'
import { isForgeAuth } from '@/lib/auth/forge-api'
import { hasSharedAuthSession } from '@/lib/supabase'
import { preserveAuthOrigin } from '@/lib/canonicalAuthOrigin'

export function landAt(path: string, location: Pick<Location, 'assign' | 'replace'> = window.location): void {
  const hop = canonicalHop(path)
  if (hop) location.replace(hop)
  else {
    // The next document boots before it can read the session. Keep this tab
    // here across reloads too: a host-only session cannot follow the shim.
    if (isForgeAuth() || !hasSharedAuthSession()) preserveAuthOrigin()
    location.assign(path)
  }
}
