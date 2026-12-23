import { useState } from 'react'
import Button from '@/components/forge-ui/button'
import Modal from '@/components/forge-ui/modal'
import { hardNavigate } from '@/lib/hardNavigate'
import { logger } from '@/lib/logger'
import { authPath } from '@/lib/paths'
import { orgFreePath } from '@/lib/paths/org'
import { isSafeReturnTo, signInRedirectFor } from '@/lib/returnTo'
import { useAuthStore } from '@/store/authStore'

/**
 * "Already have an account? Sign in", for someone on a temporary (anonymous)
 * account: the "Save your account" page (/upgrade) and the account pop-up over
 * a checkout (Billing/LinkIdentityModal).
 *
 * Those screens SAVE the temporary account by attaching an identity to it. A
 * person who already has a Reliant account wants the opposite: to leave this
 * one and sign in to theirs. Signing in replaces the session, so the
 * temporary account's chats and workspaces stay behind, and they cannot be
 * reached again: an anonymous account has no email, password or provider to
 * sign back in with, and Supabase's sign-out (scope "global", the default)
 * revokes every refresh token it had. Nothing moves work from one account to
 * another. So the action asks first, says exactly that, and Cancel (the
 * dialog's first focus) changes nothing.
 *
 * Confirming signs out, then loads the sign-in screen with a full page load,
 * as the claim page's "Sign in to claim" does (Claim/ExistingAccount.tsx): a
 * client-side navigate loses a race with the AuthGuard that notices the
 * sign-out, and an /auth visit while still signed in is sent straight back.
 */

export const SIGN_IN_ELSEWHERE_COPY = {
  prompt: 'Already have an account?',
  link: 'Sign in',
  /** Under "That email is already attached to another account". */
  emailTaken: 'Sign in to that account',
  title: 'Sign in to another account?',
  leavesWork:
    "You're using a temporary account. Signing in to another account signs you out of this one, and the chats, workspaces and other work in it stay behind. They don't move to the account you sign in to.",
  noWayBack:
    'A temporary account has no email or password, so once you sign out there is no way back into it or its work. To keep that work, cancel and save this account instead.',
  cancel: 'Cancel',
  confirm: 'Sign out and sign in',
  navigationFailed: "You're signed out, but the sign-in page didn't open.",
  openSignIn: 'Open sign-in',
} as const

/**
 * Where sign-in returns to: the page `returnTo` names, by its path alone.
 *
 * The query is dropped because that is where a checkout in progress lives
 * (`/onboarding?plan=…`, `/settings/billing?planId=…`): coming back signed in
 * to another account must land on the page, never resume the purchase. The
 * org segment is dropped because it names the temporary account's org, which
 * the other account is not a member of; the org-less path opens in that
 * account's own org. No path (and `/`) means sign-in lands on the home page.
 */
export function signInReturnPath(returnTo: string | undefined): string | undefined {
  if (!isSafeReturnTo(returnTo)) return undefined
  return signInRedirectFor(orgFreePath(new URL(returnTo, window.location.origin).pathname))
}

/** The sign-in screen, returning to `returnTo`'s page once signed in. */
export function signInHref(returnTo: string | undefined): string {
  const redirect = signInReturnPath(returnTo)
  return redirect ? `${authPath()}?redirect=${encodeURIComponent(redirect)}` : authPath()
}

export interface SignInToAnotherAccountDialogProps {
  open: boolean
  /** Closes the dialog. Nothing else happens. */
  onCancel: () => void
  /** The page the person came from; see signInReturnPath. */
  returnTo?: string
}

export function SignInToAnotherAccountDialog({ open, onCancel, returnTo }: SignInToAnotherAccountDialogProps) {
  const { signOut } = useAuthStore()
  const [working, setWorking] = useState(false)
  const [navigationFailed, setNavigationFailed] = useState(false)
  const href = signInHref(returnTo)

  const confirm = async () => {
    setWorking(true)
    try {
      await signOut()
    } catch (err) {
      // Not a reason to stop: signing in replaces the session anyway, and if
      // the temporary one survived, /auth sends them back to it unchanged.
      logger.warn('[SignInToAnotherAccount] sign-out before signing in failed', {
        message: err instanceof Error ? err.message : 'unknown',
      })
    }
    try {
      hardNavigate(href)
    } catch (err) {
      // Signed out with the page still here. This dialog may already be gone
      // (the AuthGuard shows its spinner while the sign-out runs, then sends a
      // signed-out visitor to /auth itself); if it is not, it offers the link.
      logger.error('[SignInToAnotherAccount] opening sign-in failed', {
        message: err instanceof Error ? err.message : 'unknown',
      })
      setNavigationFailed(true)
      setWorking(false)
    }
  }

  return (
    <Modal
      open={open}
      onClose={() => {
        if (!working) onCancel()
      }}
      title={SIGN_IN_ELSEWHERE_COPY.title}
      size="sm"
      footer={
        navigationFailed ? (
          <a
            href={href}
            className="inline-flex h-9 items-center rounded-md bg-primary px-4 text-sm font-medium text-primary-foreground hover:bg-primary/90"
          >
            {SIGN_IN_ELSEWHERE_COPY.openSignIn}
          </a>
        ) : (
          <>
            {/* First in the footer, so it takes the dialog's first focus:
                Enter on a dialog that just opened keeps the work. */}
            <Button variant="outline" onClick={onCancel} disabled={working}>
              {SIGN_IN_ELSEWHERE_COPY.cancel}
            </Button>
            <Button variant="danger" onClick={() => void confirm()} loading={working}>
              {SIGN_IN_ELSEWHERE_COPY.confirm}
            </Button>
          </>
        )
      }
    >
      <div className="space-y-3 text-sm" data-testid="sign-in-to-another-account">
        {navigationFailed ? (
          <p className="text-foreground">{SIGN_IN_ELSEWHERE_COPY.navigationFailed}</p>
        ) : (
          <>
            <p className="text-foreground">{SIGN_IN_ELSEWHERE_COPY.leavesWork}</p>
            <p className="text-muted-foreground">{SIGN_IN_ELSEWHERE_COPY.noWayBack}</p>
          </>
        )}
      </div>
    </Modal>
  )
}
