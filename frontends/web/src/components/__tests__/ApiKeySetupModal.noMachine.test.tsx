/**
 * The setup modal used to drop the availability hook's reason, so a browser
 * user with no machine saw only "start the sign-in helper" — and took the
 * helper for the machine they were missing. It now says why, that the helper
 * does not connect a machine, and offers the API key that needs neither.
 */
import { screen } from '@testing-library/react'
import { renderWithQuery as render } from '@/test/renderWithQuery'
import userEvent from '@testing-library/user-event'
import { describe, expect, it, vi } from 'vitest'

vi.mock('@/hooks', () => {
  const hook = () => ({
    isRunning: false,
    lastResult: null,
    start: vi.fn(),
    cancel: vi.fn(),
    reset: vi.fn(),
  })
  return {
    useClaudeOAuth: hook,
    useCodexOAuth: hook,
    useAntigravityOAuth: hook,
    useCopilotOAuth: hook,
    useOAuthAvailability: () => ({
      available: false,
      loading: false,
      recheck: vi.fn(),
      problem: 'no_machine',
      stopped: true,
    }),
  }
})

vi.mock('../../store/globalDataStore', () => ({
  useGlobalDataStore: { getState: () => ({ refetchModels: vi.fn() }) },
}))

import { ApiKeySetupModal } from '../ApiKeySetupModal'

describe('ApiKeySetupModal with no machine on the account', () => {
  it("says why, says the helper doesn't connect a machine, and offers an API key", async () => {
    const user = userEvent.setup()
    render(<ApiKeySetupModal isOpen onClose={vi.fn()} />)

    await user.click(screen.getByText('Claude subscription'))

    const problem = await screen.findByTestId('oauth-helper-problem')
    expect(problem).toHaveTextContent(/no machine is connected to your account/i)
    expect(problem).toHaveTextContent(/does not connect a machine/i)
    expect(problem).toHaveTextContent(/keeps watching for the helper/i)

    await user.click(screen.getByRole('button', { name: /paste an api key instead/i }))
    expect(screen.getByPlaceholderText('sk-ant-...')).toBeInTheDocument()
  })
})
