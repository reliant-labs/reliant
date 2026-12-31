// Connection lifecycle shared by the live streams: the user-wide stream and
// the per-chat stream. Each stream owns one instance, so they connect, back
// off, detect a dead socket and reconnect independently — a chat switch never
// touches the user stream, and a chat stream failure never takes the user
// stream down with it.

import { Code, ConnectError } from "@connectrpc/connect";
import type { ConnectionStatus } from "./events.js";
import { noopLogger, withPrefix, type Logger } from "./logger.js";

// Reconnect pacing. Each stream is a push path the UI has no other source
// for, so there is no state in which giving up permanently is correct — a
// stream that stops retrying leaves the app silently stale until a full page
// reload. We retry forever with exponential backoff capped at
// MAX_RECONNECT_DELAY_MS, and the wake triggers (online / tab-visible)
// collapse the backoff to zero the moment the user is plausibly back.
export const BASE_RECONNECT_DELAY_MS = 1_000;
export const MAX_RECONNECT_DELAY_MS = 30_000;
// Cap the exponent so Math.pow stays finite over a long outage.
const MAX_RECONNECT_EXPONENT = 6;

// A connection must stay up at least this long before we treat it as healthy
// and reset the backoff.
//
// Backoff used to reset the moment the stream reached "connected", which is the
// wrong signal: a server that accepts the stream and then immediately ends it
// is NOT a recovered server, but it looked like one, so every cycle restarted
// at attempt 1 and the exponential backoff never engaged. A server-side bug
// that ended each stream in ~5ms therefore produced an unthrottled reconnect
// storm (~20/sec for hours in dev), each cycle firing a full chat refetch.
//
// Requiring the connection to survive this window means genuine recoveries
// still reset promptly, while connect/drop churn keeps escalating the delay.
export const SHORT_LIVED_CONNECTION_MS = 10_000;

// Liveness watchdog. The server sends a heartbeat every 30s on both streams
// (internal/handlers/streaming defaultHeartbeatInterval). A half-open
// connection — backend SIGKILLed under "air", laptop slept, proxy dropped the
// socket without a FIN — never surfaces as a stream error, so "for await" just
// blocks forever and no reconnect is attempted. Treat "no event of any kind
// for 2.5 heartbeat intervals" as dead and force a reconnect.
export const STREAM_STALE_TIMEOUT_MS = 75_000;
export const WATCHDOG_TICK_MS = 15_000;

// Resume liveness check. A tab that comes back after a phone lock or a
// laptop sleep usually still believes its stream is "connected" — iOS
// suspended the socket without closing it — and the watchdog above would
// leave it sitting on that dead socket for up to 75s, missing every update
// while the reads multiplexed onto the same HTTP/2 connection hang with it.
// A live stream delivers a heartbeat every 30s, so if nothing at all has
// arrived for longer than that by the time the page has had a moment to
// drain whatever was buffered, the connection is gone: replace it now.
export const RESUME_LIVENESS_GRACE_MS = 2_000;
export const RESUME_STALE_AFTER_MS = 40_000;

// A page hidden longer than this has had its sockets at the mercy of the
// browser: a phone suspends them without closing them, so the stream can read
// "connected" and be dead, and silence is not yet measurable against the 40s
// threshold above. Past this, never trust the stream — replace it and resume
// from the cursor (a replay of nothing when it was in fact alive). Short hides
// (app switcher peek, notification shade) keep the cheaper silence check.
export const RESUME_REPLACE_AFTER_HIDDEN_MS = 10_000;
// Resume signals arrive in bursts (visibilitychange, pageshow, online, focus
// within one wake); replace the stream at most once per burst.
export const RESUME_REPLACE_MIN_INTERVAL_MS = 5_000;

// First-frame deadline. The watchdog above arms only on a connection's first
// frame, and a stream RPC has no client deadline, so an attempt whose request
// never left the page (an auth interceptor waiting on a stalled token
// refresh), or whose connection died before the server answered, used to
// wait forever while the page was visible. A healthy server sends its first
// frame (a snapshot, a replay batch or caught_up) within a second or two; past
// this much ACTIVE time (StreamEnvironment.activeNow) the attempt is replaced.
// Each consecutive expiry doubles the budget, up to the cap, so a first frame
// that is genuinely slow (a long chat's snapshot on a slow link) still lands.
export const FIRST_FRAME_TIMEOUT_MS = 15_000;
export const MAX_FIRST_FRAME_TIMEOUT_MS = 120_000;
// How often an expired budget is looked at again while the page is hidden.
const FIRST_FRAME_RECHECK_MS = 1_000;
// A host resume signal (StreamEnvironment.resumeSignals) replaces an attempt
// still waiting for its first frame only when it is at least this old: one
// wake fires several signals, and the first one already opened a fresh attempt.
export const STALLED_ATTEMPT_MIN_AGE_MS = 2_000;

/**
 * Whether a stream failure means the network connection under it died (as
 * opposed to the server ending the stream with a status). Every request
 * multiplexed onto that connection is stranded too.
 */
export function isConnectionLevelFailure(error: unknown): boolean {
  if (!(error instanceof ConnectError)) return true;
  return error.code === Code.Unknown || error.code === Code.Unavailable;
}

/** The moments a stream should stop trusting its connection and look again. */
export interface WakeHandlers {
  /** The network came back. */
  online(): void;
  /** The page's visibility changed; read it with "WakeSource.isVisible". */
  visibilityChange(): void;
  /** The page was shown; "restoredFromCache" is a back/forward-cache restore. */
  pageShow(restoredFromCache: boolean): void;
}

/**
 * Where wake signals come from. The default listens on "window"/"document"
 * when they exist (browsers, Electron renderers) and is inert elsewhere
 * (Node, workers, React Native), where a caller may supply its own.
 */
export interface WakeSource {
  subscribe(handlers: WakeHandlers): () => void;
  /** Whether the page is visible; true when there is no page to ask. */
  isVisible(): boolean;
}

export function browserWakeSource(): WakeSource {
  return {
    subscribe(handlers) {
      if (typeof window === "undefined" || typeof document === "undefined") return () => {};
      const online = (): void => handlers.online();
      const visibility = (): void => handlers.visibilityChange();
      const pageShow = (event: PageTransitionEvent): void => handlers.pageShow(event.persisted);
      window.addEventListener("online", online);
      document.addEventListener("visibilitychange", visibility);
      window.addEventListener("pageshow", pageShow);
      return () => {
        window.removeEventListener("online", online);
        document.removeEventListener("visibilitychange", visibility);
        window.removeEventListener("pageshow", pageShow);
      };
    },
    isVisible: () => typeof document === "undefined" || document.visibilityState === "visible",
  };
}

/**
 * How a stream paces and polices itself. The defaults are the chat and user
 * streams', whose server sends a heartbeat every 30 seconds and which must
 * never give up. A stream with a different protocol overrides what differs.
 */
export interface StreamTuning {
  /** First reconnect delay; doubles per attempt. */
  baseDelayMs?: number;
  /** Ceiling of the reconnect delay. */
  maxDelayMs?: number;
  /** Random extra delay, up to this much, so clients do not reconnect in step. */
  jitterMs?: number;
  /** Consecutive failed reconnects before giving up and reporting an error. Default: never. */
  maxReconnectAttempts?: number;
  /**
   * Whether silence means a dead connection: the stale-stream watchdog, and
   * the replace-on-wake handling. Off for a stream the server does not
   * heartbeat, where silence is normal.
   */
  liveness?: boolean;
  /** Credit a connection that lasted past SHORT_LIVED_CONNECTION_MS when it ends, not only while it is up. */
  creditLongConnectionOnEnd?: boolean;
  /**
   * Active time an attempt may wait for its first frame before it is replaced
   * (FIRST_FRAME_TIMEOUT_MS; doubles per consecutive expiry). 0 disables it.
   * Applies only with `liveness`.
   */
  firstFrameTimeoutMs?: number;
}

/** What a stream needs from its host, all optional. */
export interface StreamEnvironment {
  tuning?: StreamTuning;
  logger?: Logger;
  wake?: WakeSource;
  /**
   * The connection under the stream died at the network level, or the page
   * resumed with a connection it could not trust. Every request multiplexed
   * onto that connection is stranded too; a transport can replace them now.
   */
  onConnectionLost?: () => void;
  /**
   * A clock, in milliseconds, that advances only while the page is visible
   * and running. The first-frame deadline is measured on it, so time a phone
   * spent locked does not count. Default: the wall clock, with an expired
   * deadline acted on only while the page is visible.
   */
  activeNow?: () => number;
  /**
   * Resume signals the host sees and the WakeSource does not carry: a Page
   * Lifecycle resume, a clock that jumped, another stream's connection
   * failing. Each one replaces an attempt still waiting for its first frame
   * (it likely rides the dead connection). Subscribed while the stream is
   * open; returns the unsubscribe.
   */
  resumeSignals?: (listener: (reason: string) => void) => () => void;
}

/** What a stream reports about its connection. */
export interface StreamLifecycleCallbacks {
  onStatusChange?: (status: ConnectionStatus) => void;
  onError?: (error: string) => void;
}

/**
 * A server stream that reconnects forever: supersession of a replaced
 * connection, backoff that only a user wake resets, a liveness watchdog and
 * resume handling. Subclasses say how to open the stream, how to handle its
 * frames, and which setup failures are not worth retrying.
 */
export abstract class ReconnectingStream<E> {
  protected abortController: AbortController | null = null;
  // True while the stream is meant to be down: before the first start, after
  // stop(), and (the chat stream) while no chat is open.
  protected isIntentionallyClosed = false;
  protected reconnectAttempts = 0;
  // Timestamp of the last connection that stayed up long enough to count as
  // healthy. Used to distinguish a real recovery from a connect/drop churn
  // loop — see SHORT_LIVED_CONNECTION_MS.
  protected connectionOpenedAt = 0;
  protected isConnected_ = false;
  // Liveness / lifecycle bookkeeping. "connectAttemptInFlight" and
  // "reconnectTimer" exist so callers can tell "a connection is genuinely
  // being worked on" from "we hold a stale AbortController that will never
  // fire".
  protected connectAttemptInFlight = false;
  protected reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  private watchdogTimer: ReturnType<typeof setInterval> | null = null;
  protected lastEventAt = 0;
  private wakeHandlersBound = false;
  private hiddenAt: number | null = null;
  private lastResumeReplaceAt = 0;
  private resumeCheckTimer: ReturnType<typeof setTimeout> | null = null;
  // The current attempt's first-frame deadline, when it was started (wall
  // clock), and how many attempts in a row ran out of it.
  private firstFrameTimer: ReturnType<typeof setTimeout> | null = null;
  private attemptStartedAt = 0;
  private firstFrameTimeouts = 0;
  // True while this stream is reporting its own lost connection, so the
  // host's echo of that report (resumeSignals) is not taken for news.
  private reportingConnectionLost = false;
  private lastManualRetryAt: number | null = null;

  private unsubscribeWake: (() => void) | null = null;
  private unsubscribeResume: (() => void) | null = null;

  protected readonly log: Logger;
  private readonly lifecycle: StreamLifecycleCallbacks;
  private readonly wake: WakeSource;
  private readonly onConnectionLost: (() => void) | undefined;
  private readonly activeNow: () => number;
  private readonly resumeSignals: StreamEnvironment["resumeSignals"];
  private readonly tuning: Required<StreamTuning>;

  protected constructor(
    logPrefix: string,
    lifecycle: StreamLifecycleCallbacks,
    env: StreamEnvironment = {},
  ) {
    this.log = withPrefix(env.logger ?? noopLogger, logPrefix);
    this.lifecycle = lifecycle;
    this.wake = env.wake ?? browserWakeSource();
    this.onConnectionLost = env.onConnectionLost;
    this.activeNow = env.activeNow ?? (() => Date.now());
    this.resumeSignals = env.resumeSignals;
    this.tuning = {
      baseDelayMs: BASE_RECONNECT_DELAY_MS,
      maxDelayMs: MAX_RECONNECT_DELAY_MS,
      jitterMs: 1_000,
      maxReconnectAttempts: Number.POSITIVE_INFINITY,
      liveness: true,
      creditLongConnectionOnEnd: false,
      firstFrameTimeoutMs: FIRST_FRAME_TIMEOUT_MS,
      ...env.tuning,
    };
  }

  /** Tell the host the connection under the stream is gone (once per report; see reportingConnectionLost). */
  private reportConnectionLost(): void {
    if (this.reportingConnectionLost) return;
    this.reportingConnectionLost = true;
    try {
      this.onConnectionLost?.();
    } finally {
      this.reportingConnectionLost = false;
    }
  }

  /**
   * Whether a stream that ended cleanly should be reopened. A server may end a
   * stream on purpose (a replica draining); by default the answer is yes.
   */
  protected reconnectAfterCleanEnd(): boolean {
    return true;
  }

  /** Open the server stream for the connection attempt guarded by "signal". */
  protected abstract openStream(signal: AbortSignal): AsyncIterable<E>;

  /** Handle one frame of the current connection. */
  protected abstract handleEvent(event: E): void;

  /**
   * A connection attempt failed before ("delivered" false) or after its first
   * frame. Return true when the subclass has dealt with it and the generic
   * retry must not run — a refusal that every retry would repeat.
   */
  protected handleConnectFailure(_error: unknown, _delivered: boolean): boolean {
    return false;
  }

  /** Context for the reconnect log lines. */
  protected describe(): Record<string, unknown> {
    return {};
  }

  isConnected(): boolean {
    return this.isConnected_;
  }

  private setStatus(status: ConnectionStatus): void {
    this.lifecycle.onStatusChange?.(status);
  }

  // --- Wake triggers -------------------------------------------------------
  // Backoff can be sitting at 30s when the user comes back to a slept laptop or
  // a reconnected network. Both signals mean "conditions just changed" — drop
  // the backoff and retry immediately instead of making the user wait out a
  // timer (or reload the page).
  private handleOnline = (): void => {
    if (this.isIntentionallyClosed) return;
    // The network just changed under a stream that still reads "connected":
    // its socket belongs to the old network and will not say so.
    if (this.isConnected_) {
      this.replaceStreamOnResume("online");
      return;
    }
    this.log.info("Network back online — reconnecting now");
    this.reconnectNow("online");
  };

  private handleVisibilityChange = (): void => {
    if (!this.wake.isVisible()) {
      this.hiddenAt ??= Date.now();
      return;
    }
    const hiddenFor = this.hiddenAt === null ? 0 : Date.now() - this.hiddenAt;
    this.hiddenAt = null;
    if (this.isIntentionallyClosed) return;
    if (this.isConnected_) {
      if (hiddenFor >= RESUME_REPLACE_AFTER_HIDDEN_MS) {
        this.replaceStreamOnResume("visible", { hiddenForMs: hiddenFor });
        return;
      }
      this.scheduleResumeLivenessCheck();
      return;
    }
    this.log.info("Tab visible again — reconnecting now");
    this.reconnectNow("visible");
  };

  // Restored from the back/forward cache: the page was frozen, whatever the
  // stream says.
  private handlePageShow = (restoredFromCache: boolean): void => {
    if (!restoredFromCache || this.isIntentionallyClosed) return;
    this.hiddenAt = null;
    if (this.isConnected_) {
      this.replaceStreamOnResume("visible", { restoredFromCache: true });
    } else {
      this.reconnectNow("visible");
    }
  };

  /**
   * Replace a stream that claims to be connected without waiting to see
   * whether it is. Idempotent across a burst of resume signals, and bounded:
   * at most one replacement per RESUME_REPLACE_MIN_INTERVAL_MS, so a page that
   * flaps visible/hidden cannot turn into a reconnect storm.
   */
  private replaceStreamOnResume(
    reason: "visible" | "online",
    detail: Record<string, unknown> = {},
  ): void {
    const now = Date.now();
    if (now - this.lastResumeReplaceAt < RESUME_REPLACE_MIN_INTERVAL_MS) return;
    this.lastResumeReplaceAt = now;
    if (this.resumeCheckTimer !== null) {
      clearTimeout(this.resumeCheckTimer);
      this.resumeCheckTimer = null;
    }
    this.log.warn(
      `Page resumed (${reason}) with a 'connected' stream — replacing it`,
      detail,
    );
    this.reportConnectionLost();
    this.isConnected_ = false;
    this.setStatus("disconnected");
    this.reconnectNow(reason);
  }

  private scheduleResumeLivenessCheck(): void {
    if (this.resumeCheckTimer !== null) clearTimeout(this.resumeCheckTimer);
    this.resumeCheckTimer = setTimeout(() => {
      this.resumeCheckTimer = null;
      if (this.isIntentionallyClosed || !this.isConnected_) return;
      const silentFor = Date.now() - this.lastEventAt;
      if (silentFor < RESUME_STALE_AFTER_MS) return;
      this.log.warn(
        "Tab visible again but the stream has been silent — replacing the connection",
        { silentForMs: silentFor },
      );
      this.reportConnectionLost();
      this.isConnected_ = false;
      this.setStatus("disconnected");
      this.reconnectNow("visible");
    }, RESUME_LIVENESS_GRACE_MS);
  }

  protected bindWakeHandlers(): void {
    if (this.wakeHandlersBound || !this.tuning.liveness) return;
    this.unsubscribeWake = this.wake.subscribe({
      online: this.handleOnline,
      visibilityChange: this.handleVisibilityChange,
      pageShow: this.handlePageShow,
    });
    this.unsubscribeResume = this.resumeSignals?.((reason) => this.replaceStalledAttempt(reason)) ?? null;
    this.wakeHandlersBound = true;
  }

  private unbindWakeHandlers(): void {
    if (!this.wakeHandlersBound) return;
    this.unsubscribeWake?.();
    this.unsubscribeWake = null;
    this.unsubscribeResume?.();
    this.unsubscribeResume = null;
    this.hiddenAt = null;
    this.wakeHandlersBound = false;
  }

  // --- Liveness watchdog ---------------------------------------------------
  private armWatchdog(): void {
    this.lastEventAt = Date.now();
    if (this.watchdogTimer !== null) return;
    this.watchdogTimer = setInterval(() => {
      if (!this.isConnected_ || this.isIntentionallyClosed) return;

      // A connection that has stayed up this long is genuinely healthy (as
      // opposed to a server accepting and instantly ending each stream), so
      // the next disconnect starts from a fresh backoff.
      if (
        this.reconnectAttempts > 0 &&
        this.connectionOpenedAt > 0 &&
        Date.now() - this.connectionOpenedAt >= SHORT_LIVED_CONNECTION_MS
      ) {
        this.reconnectAttempts = 0;
      }

      const silentFor = Date.now() - this.lastEventAt;
      if (silentFor < STREAM_STALE_TIMEOUT_MS) return;

      this.log.warn(
        "No events (not even heartbeats) — connection is half-open, forcing reconnect",
        { silentForMs: silentFor, staleAfterMs: STREAM_STALE_TIMEOUT_MS },
      );
      // The socket is dead but `for await` will never unblock on its own.
      // reconnectNow() aborts it, which makes the orphaned loop's catch see a
      // superseded controller and bail out quietly.
      this.reportConnectionLost();
      this.isConnected_ = false;
      this.setStatus("disconnected");
      this.reconnectNow("stale");
    }, WATCHDOG_TICK_MS);
  }

  private disarmWatchdog(): void {
    if (this.watchdogTimer !== null) {
      clearInterval(this.watchdogTimer);
      this.watchdogTimer = null;
    }
  }

  // --- First-frame deadline ------------------------------------------------
  private firstFrameBudgetMs(): number {
    const base = this.tuning.firstFrameTimeoutMs;
    if (!this.tuning.liveness || base <= 0) return 0;
    const exponent = Math.min(this.firstFrameTimeouts, MAX_RECONNECT_EXPONENT);
    return Math.min(base * Math.pow(2, exponent), Math.max(base, MAX_FIRST_FRAME_TIMEOUT_MS));
  }

  private armFirstFrameDeadline(attempt: AbortController): void {
    this.clearFirstFrameDeadline();
    const budget = this.firstFrameBudgetMs();
    if (budget <= 0) return;
    const startedActive = this.activeNow();
    const check = (): void => {
      this.firstFrameTimer = null;
      if (this.abortController !== attempt || this.isConnected_ || this.isIntentionallyClosed) return;
      const waited = this.activeNow() - startedActive;
      // A hidden page's attempt is the wake handlers' to replace when it
      // comes back; only a visible page that waited out the budget acts.
      if (waited < budget || !this.wake.isVisible()) {
        this.firstFrameTimer = setTimeout(check, Math.max(FIRST_FRAME_RECHECK_MS, budget - waited));
        return;
      }
      this.firstFrameTimeouts++;
      this.log.warn("No first frame from the stream — replacing the connection attempt", {
        waitedMs: waited,
        budgetMs: budget,
        ...this.describe(),
      });
      // Supersede the attempt before aborting it, so its loop bails out
      // quietly; then retry as a failure before the first frame (backoff).
      this.abortController = null;
      attempt.abort();
      this.connectAttemptInFlight = false;
      this.reportConnectionLost();
      this.attemptReconnect();
      this.setStatus("disconnected");
    };
    this.firstFrameTimer = setTimeout(check, budget);
  }

  private clearFirstFrameDeadline(): void {
    if (this.firstFrameTimer !== null) {
      clearTimeout(this.firstFrameTimer);
      this.firstFrameTimer = null;
    }
  }

  /**
   * The host saw the page resume or a connection die (resumeSignals). An
   * attempt still waiting for its first frame was most likely opened on the
   * connection that is gone, so open a fresh one now, without touching the
   * backoff. A connected stream is left to the wake handlers and the
   * watchdog; a signal this stream raised itself is ignored.
   */
  private replaceStalledAttempt(reason: string): void {
    if (this.isIntentionallyClosed || this.reportingConnectionLost) return;
    if (!this.connectAttemptInFlight || this.isConnected_) return;
    const age = Date.now() - this.attemptStartedAt;
    if (age < STALLED_ATTEMPT_MIN_AGE_MS) return;
    this.log.warn("Resume signal while the stream waits for its first frame — replacing the attempt", {
      reason,
      waitedMs: age,
    });
    this.clearFirstFrameDeadline();
    this.abortController?.abort();
    void this.establishConnection();
  }

  protected canRetryDisconnected(): boolean {
    return !this.isIntentionallyClosed && !this.isConnected_ && !this.connectAttemptInFlight &&
      this.reconnectTimer !== null &&
      (this.lastManualRetryAt === null || Date.now() - this.lastManualRetryAt >= RESUME_REPLACE_MIN_INTERVAL_MS);
  }

  /** Accelerate a pending retry only on an explicit user request. */
  protected retryDisconnected(): boolean {
    if (!this.canRetryDisconnected()) return false;
    this.lastManualRetryAt = Date.now();
    this.reconnectNow("manual");
    return true;
  }

  /**
   * Tear down the current connection (if any) and reconnect, preserving the
   * resume cursor, so the server replays from it and nothing is lost.
   */
  protected reconnectNow(reason: string): void {
    if (this.isIntentionallyClosed) return;

    // Cancel a pending backoff timer so we don't end up with two connections.
    if (this.reconnectTimer !== null) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }

    // Whether the connection being replaced is up and delivering frames
    // (isConnected_ turns true only on a connection's first frame). Callers
    // that found the connection dead (the watchdog, a resume) clear it first.
    const replacingLiveConnection = this.isConnected_;
    // Supersede before aborting, even if the replacement has to back off.
    // Otherwise the old connection can deliver a queued frame or status
    // while no new controller has been installed yet.
    const previous = this.abortController;
    this.abortController = null;
    previous?.abort();
    this.isConnected_ = false;
    this.connectAttemptInFlight = false;
    this.disarmWatchdog();
    this.clearFirstFrameDeadline();

    // Only a user-driven wake (back online, tab visible) may collapse the
    // backoff — those are real signals that the world changed. Internal
    // triggers (resubscribe, gap resync, stale watchdog) must NOT reset it
    // while nothing is getting through: they fire in exactly the situation
    // the backoff exists to damp, and zeroing it here is what let a
    // resubscribe-per-cycle loop reconnect at full speed indefinitely.
    //
    // The exception is replacing a live connection on purpose (a gap resync,
    // a scope change). That connection delivered frames, which is the proof
    // the backoff waits for, so it is credited: the backoff restarts and the
    // replacement opens at once. Making a gap resync wait out a backoff left
    // after one earlier network failure held the chat stale for 2-30s per
    // gap. Callers pace these themselves (ChatStream's gap resync interval).
    const isUserWake = reason === "online" || reason === "visible" || reason === "manual";
    if (isUserWake || replacingLiveConnection) {
      this.reconnectAttempts = 0;
    }

    this.log.info("Immediate reconnect", {
      reason,
      attempts: this.reconnectAttempts,
    });

    // A churning internal trigger goes through the backoff path instead of
    // reconnecting instantly, so a persistent server-side fault degrades to a
    // slow retry rather than a storm.
    if (!isUserWake && this.reconnectAttempts > 0) {
      this.attemptReconnect();
      return;
    }

    // Establish new connection (creates a new AbortController)
    void this.establishConnection();
  }

  /** A connection that stayed up long enough to count as healthy starts the next backoff afresh. */
  private creditLongConnection(): void {
    if (
      this.tuning.creditLongConnectionOnEnd &&
      this.isConnected_ &&
      Date.now() - this.connectionOpenedAt >= SHORT_LIVED_CONNECTION_MS
    ) {
      this.reconnectAttempts = 0;
    }
  }

  protected async establishConnection(): Promise<void> {
    this.setStatus("connecting");
    this.connectAttemptInFlight = true;
    this.abortController = new AbortController();
    this.attemptStartedAt = Date.now();

    // Capture this connection's abort controller so we can detect if it gets
    // replaced by a reconnect before our catch block runs.
    const myAbortController = this.abortController;
    this.armFirstFrameDeadline(myAbortController);
    // Whether this attempt got as far as a first event. A refusal happens
    // during stream setup, before anything is sent.
    let delivered = false;

    try {
      for await (const event of this.openStream(myAbortController.signal)) {
        // If our controller was replaced, a new connection took over — bail out.
        if (this.abortController !== myAbortController) {
          this.log.info("Connection superseded, stopping old stream");
          return;
        }

        // Any event — including a bare heartbeat — proves the socket is alive.
        this.lastEventAt = Date.now();
        delivered = true;

        if (!this.isConnected_) {
          this.isConnected_ = true;
          this.connectAttemptInFlight = false;
          this.clearFirstFrameDeadline();
          this.firstFrameTimeouts = 0;
          this.connectionOpenedAt = Date.now();
          this.setStatus("connected");
          // Deliberately does NOT reset reconnectAttempts. Reaching
          // "connected" only proves the server accepted the stream, not that
          // it will keep it — a server that ends every stream immediately hits
          // this line on each cycle, and resetting here is what let a
          // server-side fault spin an unthrottled reconnect loop. The reset
          // now happens once the connection has survived
          // SHORT_LIVED_CONNECTION_MS (see the watchdog tick).
          if (this.tuning.liveness) this.armWatchdog();
        }

        this.handleEvent(event);
      }

      // If our controller was replaced, a new connection took over — don't reconnect.
      if (this.abortController !== myAbortController) {
        this.log.info("Connection superseded after stream end");
        return;
      }

      this.log.info("Stream ended normally");
      this.creditLongConnection();
      this.isConnected_ = false;
      this.connectAttemptInFlight = false;
      this.disarmWatchdog();
      this.clearFirstFrameDeadline();
      if (!this.isIntentionallyClosed && this.reconnectAfterCleanEnd()) {
        this.attemptReconnect();
      }
      this.setStatus("disconnected");
    } catch (error) {
      // If our controller was replaced, a new connection took over — don't reconnect.
      if (this.abortController !== myAbortController) {
        this.log.info("Connection superseded (caught error from old stream)");
        return;
      }

      this.creditLongConnection();
      this.isConnected_ = false;
      this.connectAttemptInFlight = false;
      this.disarmWatchdog();
      this.clearFirstFrameDeadline();

      if (this.isIntentionallyClosed || myAbortController.signal.aborted) {
        this.log.info("Stream aborted (intentional)");
        this.setStatus("disconnected");
        return;
      }

      if (this.handleConnectFailure(error, delivered)) return;

      const errorMessage =
        error instanceof Error ? error.message : String(error);
      this.log.error("Stream error", {
        error: errorMessage,
      });
      // The connection under the stream died; reads in flight on it will not
      // be answered either. Let the transport replace them now.
      if (isConnectionLevelFailure(error)) {
        this.reportConnectionLost();
      }
      this.lifecycle.onError?.(errorMessage);
      if (!this.isIntentionallyClosed) {
        this.attemptReconnect();
      }
      this.setStatus("error");
    }
  }

  protected attemptReconnect(): void {
    if (this.isIntentionallyClosed || this.reconnectTimer !== null) {
      return;
    }

    // Deliberately unbounded: "stop retrying" means "the UI is silently stale
    // until the user reloads" — never the right outcome. Backoff is capped at
    // MAX_RECONNECT_DELAY_MS and the online/visible wake triggers
    // short-circuit it, so a server that comes back (a rebuilt dev backend, a
    // finished deploy) is picked up promptly without hammering one that is
    // still down.
    if (this.reconnectAttempts >= this.tuning.maxReconnectAttempts) {
      this.log.error("Max reconnect attempts reached", { attempts: this.reconnectAttempts });
      this.lifecycle.onError?.("Max reconnection attempts reached");
      return;
    }

    this.reconnectAttempts++;
    const exponent = Math.min(
      this.reconnectAttempts - 1,
      MAX_RECONNECT_EXPONENT,
    );
    const delay = Math.min(
      this.tuning.baseDelayMs * Math.pow(2, exponent) + Math.random() * this.tuning.jitterMs,
      this.tuning.maxDelayMs,
    );

    this.log.info("Reconnecting", {
      attempt: this.reconnectAttempts,
      delayMs: delay,
      ...this.describe(),
    });

    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = null;
      if (!this.isIntentionallyClosed) {
        void this.establishConnection();
      }
    }, delay);
  }

  /**
   * Begin streaming: (re)arm the wake handlers and connect — immediately, or
   * after the backoff when recent attempts failed.
   */
  protected open(): void {
    this.isIntentionallyClosed = false;
    this.bindWakeHandlers();
    if (this.reconnectAttempts > 0) {
      this.attemptReconnect();
      return;
    }
    void this.establishConnection();
  }

  /**
   * Take the stream down on purpose: abort the connection, cancel every timer
   * and unbind the wake handlers. The backoff survives, so a stream closed
   * and reopened in a loop still paces itself; "resetBackoff" clears it for a
   * full teardown.
   */
  protected close(resetBackoff: boolean): void {
    this.isIntentionallyClosed = true;
    this.isConnected_ = false;
    this.connectAttemptInFlight = false;
    this.disarmWatchdog();
    this.clearFirstFrameDeadline();
    this.unbindWakeHandlers();
    if (this.reconnectTimer !== null) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = null;
    }
    if (this.resumeCheckTimer !== null) {
      clearTimeout(this.resumeCheckTimer);
      this.resumeCheckTimer = null;
    }
    if (this.abortController) {
      this.abortController.abort();
      this.abortController = null;
    }
    if (resetBackoff) {
      this.reconnectAttempts = 0;
    }
  }
}
