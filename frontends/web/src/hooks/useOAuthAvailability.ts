import { useCallback, useEffect, useState } from 'react'
import { loopbackFetchBlocked } from '@/lib/oauth-helper-navigation'
import {
  openOAuthHelperUnprobed,
  probeOAuthHelper,
  releaseOAuthHelper,
  requestOAuthHelper,
  type OAuthHelperOutcome,
  type OAuthHelperProblemReason,
} from '@/lib/oauth-local'

export interface UseOAuthAvailabilityOptions {
  /**
   * Opt in to probing the localhost OAuth helper. Defaults to `false` so the
   * 2s `http://127.0.0.1:19284/health` probe NEVER fires on mount. Probing from
   * a deployed public origin (app.reliantlabs.io) triggers Chrome's "Local
   * Network Access" permission prompt for users who never opted into local
   * OAuth — so callers must flip this to `true` only while the local-OAuth UI
   * (OAuthHelperPanel) is actually on screen. Ignored in Electron, where the
   * helper is always available and no network probe is ever made.
   */
  enabled?: boolean
}

export interface UseOAuthAvailabilityReturn {
  /** Whether the localhost OAuth helper is reachable (or Electron, which always has it). */
  available: boolean
  /** True while a health check is in flight (web mode, while enabled). */
  loading: boolean
  /**
   * Check again now and restart the poll from a clean slate (backoff reset,
   * stop lifted) — the panel's Retry button. Only acts while `enabled`.
   */
  recheck: () => void
  /**
   * Why the helper is not usable, from the most recent attempt; null while it
   * is available or before the first answer. Lets the panel say what to DO
   * ("install the desktop app") instead of only that it failed.
   */
  problem: OAuthHelperProblemReason | null
  /**
   * The hook stopped asking the SERVER, because its answer will not change by
   * waiting (the account has no machine). It still watches this computer for a
   * `reliant auth serve` started later, and asks the server once more when the
   * tab comes back into view; `recheck` starts everything again.
   */
  stopped: boolean
  /**
   * This browser cannot check for the helper at all (Safari: it blocks this
   * page's fetch to 127.0.0.1, lib/oauth-helper-navigation.ts), so
   * `available` is true without proof. Sign-in runs in a tab of its own, and
   * that tab reaching the helper or not is the check; the panel keeps the
   * instructions on screen meanwhile.
   */
  unverified: boolean
}

/**
 * The first re-check after a failure, and the unit the delay doubles from. The
 * longest a helper that just came up can go unnoticed is the current delay, so
 * this stays short; exported so tests can drive the poll on a fake clock.
 */
export const OAUTH_HELPER_POLL_INTERVAL_MS = 2000

/**
 * Ceiling on the delay between re-checks. A failing poll used to fire every 2s
 * forever — ~40 refused RPCs in a 5-minute stay on the model step, 250 in the
 * worst session — so consecutive failures back off to here.
 */
export const OAUTH_HELPER_MAX_POLL_INTERVAL_MS = 30_000

/**
 * Consecutive "no machine is connected to your account" refusals after which
 * the hook stops asking the server. That answer is about the account, not
 * about timing, so asking again only adds refused RPCs.
 *
 * It does NOT stop watching this computer: a user with no machine is exactly
 * the one who runs `reliant auth serve`, usually a minute or two after the
 * panel opened, and the panel must notice without a Retry. From here on each
 * tick is only the localhost probe (OAUTH_HELPER_PROBE_MAX_POLL_INTERVAL_MS).
 */
export const OAUTH_HELPER_NO_MACHINE_STOP_AFTER = 2

/**
 * Ceiling on the delay between localhost-only probes once the server has
 * answered "no machine". Lower than OAUTH_HELPER_MAX_POLL_INTERVAL_MS because
 * nothing reaches the server: a probe is one fetch to 127.0.0.1, and the user
 * is waiting with a terminal open. Probing pauses while the tab is hidden.
 */
export const OAUTH_HELPER_PROBE_MAX_POLL_INTERVAL_MS = 10_000

/**
 * Determines whether OAuth flows (Claude/Codex) can run.
 *
 * - **Electron**: always available immediately (daemon handles it); no network
 *   probe is ever made.
 * - **Web**: probes `http://127.0.0.1:19284/health` and requires the response to
 *   identify itself as reliant — served either by `reliant daemon start` running
 *   on THIS machine or by a standalone `reliant auth serve`. Probing only once
 *   `enabled` is `true`: callers set it while the local-OAuth UI is on screen, so
 *   the probe (and Chrome's Local Network Access prompt) never fires for users
 *   who never chose the local-OAuth path. While enabled + unavailable, polls
 *   (2s, backing off) so the UI flips automatically when the helper appears,
 *   including after the server has said the account has no machine.
 *
 * The probe doubles as the CO-LOCATION test. Whether the daemon is on the same
 * machine as the browser cannot be answered from the server side — it knows its
 * hostname and instance id, but not which machine rendered this page, and behind
 * NAT many machines share one address. Reaching it on localhost is the proof.
 */
export function useOAuthAvailability(
  { enabled = false }: UseOAuthAvailabilityOptions = {},
): UseOAuthAvailabilityReturn {
  const isElectron = !!window.electronAPI

  const [available, setAvailable] = useState(isElectron)
  // Not "loading" until we actually probe (web + enabled).
  const [loading, setLoading] = useState(false)
  const [problem, setProblem] = useState<OAuthHelperProblemReason | null>(null)
  const [stopped, setStopped] = useState(false)
  const [unverified, setUnverified] = useState(false)
  // Bumped by `recheck`: restarts the loop below from a clean slate (backoff
  // reset, stop lifted), which is what an explicit Retry means.
  const [attempt, setAttempt] = useState(0)

  const recheck = useCallback(() => {
    if (isElectron) {
      setAvailable(true)
      setLoading(false)
      return
    }
    setStopped(false)
    setAttempt((n) => n + 1)
  }, [isElectron])

  // Ask the daemon to OPEN the port when the panel appears, confirm it is
  // reachable here, then keep checking — in BOTH directions — for as long as
  // the panel is on screen.
  //
  // Requesting rather than merely probing is what removes the second terminal
  // command: a connected daemon on this machine opens the port on demand, so
  // `reliant auth serve` is only needed when the daemon is remote or absent.
  // The request is also the co-location test — see requestOAuthHelper.
  //
  // The poll runs both ways because `available` is a live signal, not a latch:
  // if the user Ctrl-C's `reliant auth serve`, the panel must fall back to the
  // instructions within one tick instead of offering a login that dies with a
  // raw "Failed to fetch". A failed bare probe is not proof of absence — the
  // port may still be opening, or may have closed on an idle timeout — so the
  // tick ASKS again before it reports false, which is also what reopens it.
  //
  // In Electron we never touch the network; while disabled we stay quiet so
  // nothing fires for users who never chose the local-OAuth path.
  // A browser that cannot fetch the helper cannot probe it either: every
  // probe would fail as "not running" however it is, and the co-location
  // check would release a port the daemon just opened on THIS computer. So
  // ask the daemon to open its port (a local one then serves the sign-in tab),
  // skip the probe, and let the sign-in tab be the check.
  useEffect(() => {
    if (isElectron || !enabled || !loopbackFetchBlocked()) return
    let cancelled = false
    let heldOpen = false
    setLoading(true)
    void (async () => {
      heldOpen = await openOAuthHelperUnprobed()
      if (cancelled) {
        if (heldOpen) void releaseOAuthHelper()
        return
      }
      setAvailable(true)
      setUnverified(true)
      setProblem(null)
      setLoading(false)
    })()
    return () => {
      cancelled = true
      if (heldOpen) void releaseOAuthHelper()
    }
  }, [enabled, isElectron, attempt])

  useEffect(() => {
    if (isElectron || !enabled || loopbackFetchBlocked()) return
    let cancelled = false
    let timer: ReturnType<typeof setTimeout> | undefined
    let failures = 0
    let noMachineRefusals = 0
    let heldOpen = false
    // The server said "no machine" OAUTH_HELPER_NO_MACHINE_STOP_AFTER times
    // running: stop asking it, keep probing localhost (see the constant).
    let probeOnly = false
    // A tick that came due while the tab was hidden; the next
    // visibilitychange to visible runs it.
    let pausedWhileHidden = false
    let inFlight = false

    const setProbeOnly = (next: boolean) => {
      probeOnly = next
      setStopped(next)
    }

    const apply = (outcome: OAuthHelperOutcome) => {
      if (outcome.ready) {
        failures = 0
        noMachineRefusals = 0
        // A standalone `reliant auth serve` was not opened by the daemon, so
        // there is nothing to release (and with no machine the release would
        // be a refused RPC).
        heldOpen = outcome.health.source !== 'auth-serve'
        setProbeOnly(false)
        setAvailable(true)
        setProblem(null)
        return
      }
      heldOpen = false
      failures += 1
      noMachineRefusals =
        outcome.reason === 'no_machine' ? noMachineRefusals + 1 : 0
      // Any other answer means the account has a machine now: back to asking.
      if (outcome.reason !== 'no_machine') setProbeOnly(false)
      setAvailable(false)
      setProblem(outcome.reason)
    }

    const scheduleNext = () => {
      if (cancelled) return
      if (!probeOnly && noMachineRefusals >= OAUTH_HELPER_NO_MACHINE_STOP_AFTER) {
        setProbeOnly(true)
      }
      const delay = Math.min(
        OAUTH_HELPER_POLL_INTERVAL_MS * 2 ** Math.max(0, failures - 1),
        probeOnly
          ? OAUTH_HELPER_PROBE_MAX_POLL_INTERVAL_MS
          : OAUTH_HELPER_MAX_POLL_INTERVAL_MS,
      )
      timer = setTimeout(() => void tick(), delay)
    }

    // Whatever the check throws is "not running", never a halt: a poll that
    // dies on one rejection (a failed lazy import, an unexpected RPC error)
    // would stop re-checking for the rest of the panel's life.
    //
    // Without `askServer` it is the bare probe, and null means "still not
    // there": the server's last answer (no machine) stands.
    const check = async (
      askServer: boolean,
    ): Promise<OAuthHelperOutcome | null> => {
      try {
        const health = await probeOAuthHelper()
        if (health?.ready) return { ready: true, health }
        return askServer ? await requestOAuthHelper() : null
      } catch {
        return askServer ? { ready: false, reason: 'not_running' } : null
      }
    }

    const tick = async (askServer = !probeOnly) => {
      timer = undefined
      // A hidden tab cannot show the result, and a user who went to a terminal
      // comes back to it: wait for that instead of probing in the background.
      if (document.visibilityState === 'hidden') {
        pausedWhileHidden = true
        return
      }
      inFlight = true
      const outcome = await check(askServer)
      inFlight = false
      if (cancelled) return
      if (outcome) apply(outcome)
      else failures += 1
      scheduleNext()
    }

    // Coming back to the tab is when a helper (or a machine) started in the
    // meantime matters, so check at once rather than on the backoff. While
    // probe-only this is also the one time the server is asked again — a
    // daemon started since opens its helper only on request — bounded by the
    // user switching tabs, not by a timer.
    const onVisibilityChange = () => {
      if (cancelled || document.visibilityState === 'hidden' || inFlight) return
      if (!pausedWhileHidden && !probeOnly) return
      pausedWhileHidden = false
      if (timer) clearTimeout(timer)
      void tick(true)
    }
    document.addEventListener('visibilitychange', onVisibilityChange)

    void (async () => {
      setLoading(true)
      let outcome: OAuthHelperOutcome
      try {
        outcome = await requestOAuthHelper()
      } catch {
        outcome = { ready: false, reason: 'not_running' }
      }
      if (cancelled) return
      apply(outcome)
      setLoading(false)
      scheduleNext()
    })()

    return () => {
      cancelled = true
      document.removeEventListener('visibilitychange', onVisibilityChange)
      if (timer) clearTimeout(timer)
      // Release the port when the panel goes away. The daemon's idle timeout
      // is the backstop for a tab that closes without unmounting; this is the
      // fast path that keeps the listener's life equal to the task. Skipped
      // when nothing was opened: with no machine the release is itself a
      // refused RPC.
      if (heldOpen) void releaseOAuthHelper()
    }
  }, [enabled, isElectron, attempt])

  return { available, loading, recheck, problem, stopped, unverified }
}
