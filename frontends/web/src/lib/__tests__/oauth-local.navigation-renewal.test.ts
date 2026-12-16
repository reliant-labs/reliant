import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { openOAuthHelperUnprobed, startOAuthViaLocalServer } from '../oauth-local'
import type { OAuthHelperWindow } from '../oauth-helper-navigation'

const mocks = vi.hoisted(() => ({
  open: vi.fn(),
  navigate: vi.fn(),
}))
vi.mock('@/lib/connect', () => ({
  connectClient: () => ({ openOAuthHelper: mocks.open }),
}))
vi.mock('@/gen/reliant/v1/daemon_pb', () => ({ DaemonService: {} }))
vi.mock('../oauth-helper-navigation', () => ({
  startOAuthViaNavigation: (...args: unknown[]) => mocks.navigate(...args),
}))

// Both Claude and Codex use this shared entry after opening a tab in the click.
describe('Safari sign-in helper renewal', () => {
  const template = 'https://provider.example/authorize?state=test'
  let helperWindow: OAuthHelperWindow
  let listening: boolean

  beforeEach(() => {
    vi.useFakeTimers()
    listening = false
    helperWindow = { window: {} as Window, close: vi.fn() }
    mocks.open.mockReset().mockImplementation(async () => {
      listening = true
      setTimeout(() => { listening = false }, 10 * 60 * 1000)
    })
    mocks.navigate.mockReset().mockImplementation(async () => {
      expect(listening).toBe(true)
      return { code: 'code', state: 'test', redirectUri: 'http://localhost/callback' }
    })
  })
  afterEach(() => vi.useRealTimers())

  it('reopens an expired helper before navigating on every Login', async () => {
    // Opening Settings starts the helper, but cannot keep it alive forever.
    await openOAuthHelperUnprobed()
    for (let attempt = 0; attempt < 2; attempt++) {
      await vi.advanceTimersByTimeAsync(11 * 60 * 1000)
      expect(listening).toBe(false)
      const login = startOAuthViaLocalServer(template, undefined, helperWindow)
      expect(mocks.navigate).toHaveBeenCalledTimes(attempt)
      await expect(login).resolves.toMatchObject({ code: 'code' })
      expect(mocks.open).toHaveBeenCalledTimes(attempt + 2)
      expect(mocks.navigate).toHaveBeenLastCalledWith(
        'http://127.0.0.1:19284', template, helperWindow, undefined,
      )
    }
  })

  it('waits for the daemon to bind before navigation', async () => {
    let opened!: () => void
    mocks.open.mockImplementation(() => new Promise<void>((resolve) => {
      opened = () => { listening = true; resolve() }
    }))
    const login = startOAuthViaLocalServer(template, undefined, helperWindow)
    await vi.advanceTimersByTimeAsync(0)
    expect(mocks.navigate).not.toHaveBeenCalled()
    opened()
    await login
    expect(mocks.navigate).toHaveBeenCalledTimes(1)
  })

  it('still navigates to a standalone helper when the daemon is absent', async () => {
    listening = true // standalone auth serve, not owned by the daemon
    mocks.open.mockRejectedValue(new Error('no machine'))
    await expect(startOAuthViaLocalServer(template, undefined, helperWindow))
      .resolves.toMatchObject({ code: 'code' })
    expect(mocks.navigate).toHaveBeenCalledTimes(1)
  })
})
