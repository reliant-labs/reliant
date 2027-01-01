import { useEffect, useState } from 'react'
import { useQueryClient } from '@tanstack/react-query'
import { AlertTriangle, Loader2 } from 'lucide-react'
import Modal from '../forge-ui/modal'
import Input from '../forge-ui/input'
import Button from '@/components/forge-ui/button';
import type {
  AccountDeletionWalletQuote,
  DeleteAccountResponse,
  RefundDestination,
} from '../../gen/reliant/v1/account_pb'
import {
  accountServiceKeys,
  useDeleteAccount,
  usePreviewAccountDeletion,
} from '../../hooks/account-service-hooks_gen'
import { logger } from '../../lib/logger'
import { formatCentsAsDollars } from './cloud/billingUtils'
import { PRIVACY_POLICY_URL } from './privacyLinks'

interface DeleteAccountDialogProps {
  isOpen: boolean
  onClose: () => void
  /** Called after the account has been deleted, to sign the user out. */
  onDeleted: () => void
}

/**
 * Confirmation dialog for account deletion.
 *
 * Two deliberate design choices, both about making an irreversible action
 * feel irreversible:
 *
 * 1. It shows REAL counts fetched from the server, not a generic warning. "3
 *    projects, 47 chats, 1,204 messages" is information a user can weigh;
 *    "this cannot be undone" is not.
 * 2. It states plainly what survives deletion — chiefly billing records, kept
 *    as financial documents with the personal details scrubbed. The server
 *    sends that list rather than this component owning the copy, which is why
 *    the scope has widened twice (control-plane account, then the sign-in
 *    identity) without this file changing.
 *
 * The typed-email confirmation is enforced by the server too; the field here
 * is the speed bump, not the security boundary.
 *
 * Money: a wallet balance does not block deletion. The paid part is refunded
 * to the card that paid for it and promotional credit is forfeited, and the
 * dialog states both in dollars before the user confirms. Every amount comes
 * from the server's quote — this component formats numbers, it never derives
 * one.
 */
export function DeleteAccountDialog({ isOpen, onClose, onDeleted }: DeleteAccountDialogProps) {
  const queryClient = useQueryClient()
  const deleteAccount = useDeleteAccount()
  // Read on every open, never retried silently: a failed preview says so and
  // the user reopens. Its entry is dropped on close (below), so a reopen shows
  // the loading state rather than a previous count. It is off while a delete
  // runs and after one succeeds, so the delete's invalidation does not re-read
  // an account that no longer exists.
  const previewQuery = usePreviewAccountDeletion(
    {},
    {
      enabled: isOpen && !deleteAccount.isPending && !deleteAccount.isSuccess,
      staleTime: 0,
      retry: false,
    }
  )
  const preview = previewQuery.data ?? null
  const isLoadingPreview = previewQuery.isFetching && !preview
  const [typedConfirmation, setTypedConfirmation] = useState('')
  const [isDeleting, setIsDeleting] = useState(false)
  const [error, setError] = useState<string | null>(null)
  // Set when the account was deleted but a refund still needs support. The
  // user is told before they are signed out, rather than left to wonder.
  const [pendingRefund, setPendingRefund] = useState<DeleteAccountResponse | null>(null)
  const resetDelete = deleteAccount.reset

  useEffect(() => {
    if (!isOpen) {
      // Reset on close so reopening never shows a stale count or a
      // half-typed confirmation from a previous attempt.
      queryClient.removeQueries({ queryKey: accountServiceKeys.previewAccountDeletion.all })
      resetDelete()
      setTypedConfirmation('')
      setError(null)
      setPendingRefund(null)
    }
  }, [isOpen, queryClient, resetDelete])

  useEffect(() => {
    if (previewQuery.error) {
      logger.error('[DeleteAccount] preview failed', previewQuery.error)
      setError('Could not load your account details. Please try again.')
    }
  }, [previewQuery.error])

  // An anonymous session has no email to type, so there is nothing to
  // confirm — the dialog itself is the confirmation.
  const requiredEmail = preview?.confirmEmail ?? ''
  const needsTypedConfirmation = requiredEmail !== ''
  const confirmationMatches =
    !needsTypedConfirmation ||
    typedConfirmation.trim().toLowerCase() === requiredEmail.trim().toLowerCase()

  const handleDelete = async () => {
    setIsDeleting(true)
    setError(null)
    try {
      const resp = await deleteAccount.mutateAsync({ confirmEmail: typedConfirmation })
      if (resp.refundPending) {
        setPendingRefund(resp)
        setIsDeleting(false)
        return
      }
      onDeleted()
    } catch (err) {
      logger.error('[DeleteAccount] delete failed', err)
      setError(
        err instanceof Error
          ? err.message
          : 'Account deletion failed. Nothing was deleted — please try again.'
      )
      setIsDeleting(false)
    }
  }

  const counts: Array<{ label: string; value: bigint | undefined }> = [
    { label: 'Projects', value: preview?.projectCount },
    { label: 'Chats', value: preview?.chatCount },
    { label: 'Workspaces', value: preview?.worktreeCount },
    { label: 'Messages', value: preview?.messageCount },
  ]

  if (pendingRefund) {
    return (
      <Modal open={isOpen} onClose={onDeleted} title="Account deleted" size="md">
        <div className="space-y-5 p-1">
          <p className="text-sm">
            Your account has been deleted. Some records are kept, as our{' '}
            <PrivacyPolicyLink /> describes.
          </p>
          <p className="text-sm text-muted-foreground">
            We couldn&apos;t refund {formatCentsAsDollars(pendingRefund.refundOwedCents)} to your
            card automatically. Our support team will refund it to your original payment method,
            and your account deletion will be finalized once that&apos;s done. You don&apos;t need
            to do anything.
          </p>
          <div className="flex justify-end pt-1">
            <Button onClick={onDeleted}>Done</Button>
          </div>
        </div>
      </Modal>
    )
  }

  return (
    <Modal open={isOpen} onClose={onClose} title="Delete account" size="md">
      <div className="space-y-5 p-1">
        <div className="flex items-start gap-3">
          <div className="p-2 bg-destructive/10 rounded-lg shrink-0">
            <AlertTriangle className="w-5 h-5 text-destructive-ink" />
          </div>
          <p className="text-sm text-muted-foreground">
            This permanently deletes your account and most of its data. It cannot be undone.
          </p>
        </div>

        {isLoadingPreview && (
          <div className="flex items-center gap-2 text-sm text-muted-foreground">
            <Loader2 className="w-4 h-4 animate-spin" />
            Loading your account details...
          </div>
        )}

        {preview && (
          <>
            <div>
              <h4 className="text-sm font-medium mb-2">This will be deleted</h4>
              <ul className="space-y-1">
                {counts.map(({ label, value }) => (
                  <li key={label} className="flex justify-between text-sm">
                    <span className="text-muted-foreground">{label}</span>
                    <span className="font-medium tabular-nums">
                      {(value ?? 0n).toString()}
                    </span>
                  </li>
                ))}
              </ul>
              {preview.hasProviderCredentials && (
                <p className="text-xs text-muted-foreground mt-2">
                  Your connected provider accounts (Claude, Codex, Copilot) and
                  API keys will be disconnected. You can re-link them on a new
                  account.
                </p>
              )}
            </div>

            {preview.wallet && <WalletSettlementSummary quote={preview.wallet} />}

            {preview.retainedElsewhere.length > 0 && (
              <div className="rounded-lg border border-border/60 bg-background p-3">
                <h4 className="text-sm font-medium mb-2">This will NOT be deleted</h4>
                <ul className="space-y-1.5">
                  {preview.retainedElsewhere.map((line) => (
                    <li key={line} className="text-xs text-muted-foreground">
                      {line}
                    </li>
                  ))}
                </ul>
                <p className="text-xs text-muted-foreground mt-2">
                  Our <PrivacyPolicyLink /> has the details.
                </p>
              </div>
            )}

            {needsTypedConfirmation && (
              <div>
                <label
                  htmlFor="delete-account-confirm"
                  className="block text-sm font-medium mb-1.5"
                >
                  Type <span className="font-mono">{requiredEmail}</span> to confirm
                </label>
                <Input
                  id="delete-account-confirm"
                  value={typedConfirmation}
                  onChange={(e) => setTypedConfirmation(e.target.value)}
                  placeholder={requiredEmail}
                  autoComplete="off"
                  spellCheck={false}
                  disabled={isDeleting}
                  className="forge-ui"
                />
              </div>
            )}
          </>
        )}

        {error && (
          <div className="rounded-lg border border-destructive/20 bg-destructive/10 p-3">
            <p className="text-sm text-destructive-ink">{error}</p>
          </div>
        )}

        <div className="flex justify-end gap-2 pt-1">
          <Button variant="ghost" onClick={onClose} disabled={isDeleting}>
            Cancel
          </Button>
          <Button
            variant="danger"
            onClick={handleDelete}
            disabled={!preview || !confirmationMatches || isDeleting}
            leftIcon={isDeleting ? <Loader2 className="w-3 h-3 animate-spin" /> : undefined}
          >
            {isDeleting ? 'Deleting...' : 'Delete my account'}
          </Button>
        </div>
      </div>
    </Modal>
  )
}

function PrivacyPolicyLink() {
  return (
    <a href={PRIVACY_POLICY_URL} target="_blank" rel="noopener noreferrer" className="underline">
      privacy policy
    </a>
  )
}

/** "your visa card ending ••••1234", or the original payment method when unknown. */
function cardPhrase(d: RefundDestination): string {
  if (!d.cardLast4) return 'your original payment method'
  return `your card ending ••••${d.cardLast4}`
}

function refundSentence(quote: AccountDeletionWalletQuote): string {
  const dests = quote.destinations
  if (dests.length <= 1) {
    const to = dests[0] ? cardPhrase(dests[0]) : 'your original payment method'
    return `We'll refund ${formatCentsAsDollars(quote.refundCents)} to ${to}`
  }
  const parts = dests.map((d) => `${formatCentsAsDollars(d.amountCents)} to ${cardPhrase(d)}`)
  return `We'll refund ${formatCentsAsDollars(quote.refundCents)}: ${parts.join(', ')}`
}

/**
 * What happens to the wallet. Phrased as one sentence where it can be —
 * "We'll refund $X to your card ending ••••1234; $Y of promotional credit
 * will be forfeited" — because that is the decision the user is weighing.
 */
function WalletSettlementSummary({ quote }: { quote: AccountDeletionWalletQuote }) {
  const refunds = quote.refundCents > 0n
  const forfeits = quote.forfeitedPromoCents > 0n
  const owed = quote.unrefundableCents > 0n
  if (!refunds && !forfeits && !owed) return null

  const forfeitClause = `${formatCentsAsDollars(quote.forfeitedPromoCents)} of promotional credit will be forfeited`
  let headline: string | null = null
  if (refunds && forfeits) headline = `${refundSentence(quote)}; ${forfeitClause}.`
  else if (refunds) headline = `${refundSentence(quote)}.`
  else if (forfeits) headline = `${forfeitClause.charAt(0).toUpperCase()}${forfeitClause.slice(1)}.`

  return (
    <div
      className="rounded-lg border border-border/60 bg-background p-3 space-y-1.5"
      data-testid="delete-account-wallet"
    >
      <h4 className="text-sm font-medium">Your wallet balance</h4>
      {headline && <p className="text-sm">{headline}</p>}
      {owed && (
        <p className="text-xs text-muted-foreground">
          {formatCentsAsDollars(quote.unrefundableCents)} can&apos;t be refunded to your card
          automatically. Our support team will refund it to you after your account is deleted.
        </p>
      )}
    </div>
  )
}
