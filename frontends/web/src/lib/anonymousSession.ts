import { getAuthIdentity, type AuthIdentity } from "@/lib/auth/use-auth";

/**
 * Only genuine anonymous Supabase sessions are anonymous; api-key / mock /
 * dev synthetic users and forge sessions are not, and must not be pushed
 * through an identity link they cannot complete. Read imperatively so the
 * check sees the session as it is at the moment of the action.
 */
export function isAnonymousSession(): boolean {
  return getAuthIdentity()?.isAnonymous === true;
}

/**
 * Whether this person has no email and can add one here: a Supabase session
 * without an address. An API key is nobody's session, and forge sign-in admits
 * only accounts with a verified address and links none.
 */
export function canAddAccountEmail(identity: AuthIdentity | null): boolean {
  return identity !== null && !identity.isApiKey && identity.provider === "supabase" && !identity.email;
}
