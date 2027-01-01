import type { ComponentProps } from 'react'
import { Loader2 } from 'lucide-react'
import { cn } from '@/lib/utils'
import { SocialProviderIcon, type SocialProvider } from './icons/SocialProviderIcon'

interface OAuthButtonProps extends Omit<ComponentProps<'button'>, 'children'> {
  provider: SocialProvider
  /**
   * This provider's sign-in is in flight. Starting a provider round-trip can
   * take seconds before the browser moves, so the button must acknowledge the
   * click — otherwise the screen looks inert and users click again.
   *
   * Pass this ONLY for the provider that was actually clicked. Driving every
   * button from one shared flag makes the app look like it is signing in with
   * a provider the user never chose.
   */
  loading?: boolean
}

const providerNames: Record<SocialProvider, string> = {
  google: 'Google',
  github: 'GitHub',
  apple: 'Apple',
}

export function OAuthButton({ provider, loading = false, disabled, ...props }: OAuthButtonProps) {
  const name = providerNames[provider]

  return (
    <button
      type="button"
      // Disabled while ANY provider is in flight (the caller passes `disabled`
      // for the others), so a second click cannot start a competing sign-in.
      disabled={loading || disabled}
      // aria-busy tracks this provider alone: a screen reader should announce
      // the one the user chose as busy, not the whole row.
      aria-busy={loading}
      data-testid={`oauth-button-${provider}`}
      className={cn(
        'w-full inline-flex justify-center items-center py-2.5 px-4',
        'border rounded-lg shadow-sm text-sm font-medium',
        'transition duration-200',
        'disabled:opacity-50 disabled:cursor-not-allowed',
        'focus:outline-none focus:ring-2 focus:ring-ring focus:ring-offset-2',
        // White in both modes: Apple allows its button only in black or white,
        // and black disappears on the dark canvas. One fill keeps them a set.
        'bg-white text-black border-black/20 hover:brightness-95',
      )}
      {...props}
    >
      {/* A fixed-width row, so the logos line up across the stacked buttons. */}
      <span className="flex w-[11.5rem] items-center gap-3 whitespace-nowrap">
        {loading ? (
          <Loader2 className="w-5 h-5 shrink-0 animate-spin" aria-hidden="true" />
        ) : (
          <SocialProviderIcon provider={provider} className="w-5 h-5 shrink-0" />
        )}
        <span>{loading ? `Connecting to ${name}...` : `Continue with ${name}`}</span>
      </span>
    </button>
  )
}
