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

export function landAt(path: string): void {
  const hop = canonicalHop(path)
  if (hop) window.location.replace(hop)
  else window.location.assign(path)
}
