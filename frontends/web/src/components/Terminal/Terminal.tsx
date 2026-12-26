import { useCallback, useEffect, useRef, useState } from "react";
import { Terminal as XTerm } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";
import { WebLinksAddon } from "@xterm/addon-web-links";
import { WebglAddon } from "@xterm/addon-webgl";
import { Loader2 } from "lucide-react";
import "@xterm/xterm/css/xterm.css";
import { logger } from "../../lib/logger";
import { supabase } from "../../lib/supabase";
import { cn } from "../../lib/utils";
import { MONACO_FONT_FAMILY } from "../../lib/monacoTheme";
import { useDaemonStatus } from "../../hooks/useDaemonStatus";
import { useDaemonWait } from "../../hooks/useDaemonWait";
import { DaemonWaitState } from "../DaemonWaitState";
import { MoveChatToMachineButton } from "../Chat/MoveChatToMachineButton";
import { NoMachineState } from "../NoMachineState";
import { useTerminalStore } from "../../store/terminalStore";
import { useSidebarStore } from "../../store/sidebarStore";
import { reliantApiBaseUrl } from "../../lib/connect";
import { isForgeAuth } from "../../lib/auth/forge-api";
import { daemonLabel } from "../Automations/daemonChoices";
import { isAwakeMachine } from "../../lib/chatMachine";
import { DaemonStatus } from "../../gen/reliant/v1/daemon_registry_pb";
import { pageActivity } from "../../lib/pageActivity";
import {
  redactedTerminalWSURL,
  startTerminalSessionSpan,
  type TerminalSessionSpan,
} from "./terminalTrace";
import { desktopTerminalSocket } from "@/lib/desktop-terminal-socket";

interface TerminalProps {
  sessionId: string;
  workingDir?: string;
  worktreeId?: string;
  /** The project the terminal belongs to. */
  projectId?: string;
  /**
   * The chat the terminal was opened beside. The server opens a terminal on
   * the machine holding its workspace: a branch workspace's own machine, and
   * for the main checkout this chat's machine.
   */
  chatId?: string;
  /**
   * This is the terminal the user is looking at: the panel is open, this tab is
   * selected, and it belongs to the current workspace. Only the active
   * terminal claims a focus request.
   */
  active?: boolean;
  onExit?: () => void;
  className?: string;
}

const WS_RECONNECT_BASE_DELAY = 1000;
const WS_RECONNECT_MAX_DELAY = 20000;
const WS_MAX_RECONNECT_ATTEMPTS = 10;
// Slow fallback retry cadence while the daemon is known to be offline. The
// real reconnect trigger in that state is the daemon-status subscription
// flipping to online; this timer only guards against stale client-side status.
const DAEMON_OFFLINE_RETRY_DELAY = 30000;
// How long an OPEN socket gets to answer a liveness ping after the page wakes.
// A laptop that slept can leave the browser holding a dead socket in OPEN state
// until TCP notices, minutes later; a live one answers in a round trip — but on
// a saturated machine that round trip took longer than the 4s this used to be,
// and every terminal of the page was replaced at once, each with a new shell
// (research/2026-11-04-terminal-incident.md).
export const WAKE_PROBE_TIMEOUT = 10_000;
// Pings an OPEN socket gets after a wake before it is replaced: one silence can
// be a slow server, two in a row is a dead socket. Replacing it costs the shell.
export const WAKE_PROBE_ATTEMPTS = 2;
// Wake signals arrive in bursts (visibilitychange, pageshow, online within one
// wake); act on the first.
const WAKE_DEDUPE_WINDOW = 1000;
// A socket still CONNECTING this long after a wake was started before the
// sleep or is stuck; younger than this it is the attempt the wake just made.
const WAKE_CONNECT_GRACE = 5000;
// How long the daemon must stay offline before the terminal tears down a
// session over it.
//
// `daemonOnline` is derived from a 5s poll, and a daemon dropping out of one
// ListDaemons response is both common and self-healing — a daemon that
// reconnects flips to DISCONNECTED for a tick on the way through. Acting on
// the first offline observation would close a healthy websocket and replace a
// live session with an overlay for a machine that never actually went away,
// which is a worse failure than the one this transition fixes. A grace period
// longer than one poll interval means two consecutive observations have to
// agree before we act.
const DAEMON_OFFLINE_GRACE_DELAY = 6000;
// How long a paused terminal waits for its machine before it gives up on the
// shell and goes the way of a terminal that cannot resume. The server waits as
// long for a machine to reconnect (DaemonReconnectGrace in internal/toolexec).
export const TERMINAL_RESUME_TIMEOUT_MS = 90_000;
// The server's `code` on an "error" when the daemon refused the requested
// working directory because it is not on the machine — most often a project
// whose clone is still running. See wsErrorWorkingDirUnavailable in
// internal/handlers/terminal/terminal_ws.go.
const WORKING_DIR_UNAVAILABLE_CODE = "working_dir_unavailable";
// The working directory is gone for good — its workspace was archived,
// deleted, or removed from disk — so no retry can open a shell there. The
// server's working_dir_unavailable used to cover this too, and the client
// retried it forever: one hidden terminal for a removed worktree retried every
// ~12s for five hours in prod (2026-10-08, 905 server WARNs).
const WORKING_DIR_MISSING_CODE = "working_dir_missing";
// The account has no machine at all (internal/handlers/terminal wsErrorNoMachine).
const TERMINAL_NO_MACHINE_CODE = "no_machine";
// The machine is starting, asleep or not connected (wsErrorDaemonUnavailable).
// The code is the signal; the message text is display copy.
const DAEMON_UNAVAILABLE_CODE = "daemon_unavailable";
// The machine is connected but did not open the shell within the server's
// bound (wsErrorMachineNotAnswering) — saturated or wedged. Shown with the
// machine's name and a retry; not retried on a timer, which on a machine at
// load 220 only adds load.
const MACHINE_NOT_ANSWERING_CODE = "machine_not_answering";
// The terminal's machine has no checkout of the project (wsErrorCheckoutMissing).
// The server's message names the machine and the way out.
const CHECKOUT_MISSING_CODE = "checkout_missing";
// The machine came back without this terminal's shell (wsErrorSessionGone). The
// server closes the socket and the reconnect opens a new shell.
const SESSION_GONE_CODE = "session_gone";
// How long one connection attempt may take, from asking for the auth token to
// the server's "init" or "error". The server bounds the session create at 30s;
// past this nothing is coming (the API server is unreachable, or a proxy holds
// the upgrade), and the terminal says so instead of spinning forever.
export const TERMINAL_CONNECT_TIMEOUT_MS = 45_000;
// Retry cadence while waiting for that directory. Polling is the only signal
// that it has appeared, so the cap stays short enough that the shell opens
// soon after a clone lands. Not counted against WS_MAX_RECONNECT_ATTEMPTS: a
// clone can outlast that budget, and giving up would leave the user to
// reconnect by hand.
const WORKING_DIR_RETRY_BASE_DELAY = 2000;
const WORKING_DIR_RETRY_MAX_DELAY = 10000;

/**
 * Terminal connection lifecycle:
 * - connecting:            initial session attempt (or a retry after the daemon came back)
 * - connected:             session established (server sent "init")
 * - paused:                the machine's connection dropped and the server keeps the shell's session; no input is sent until it resumes
 * - reconnecting:          session dropped while a daemon is online; auto-retrying with backoff
 * - waiting_for_daemon:    no daemon connected; retries are gated on daemon status
 * - waiting_for_directory: the working directory is not on the machine (yet); retrying until it is
 * - folder_missing:        the working directory no longer exists and will not come back; no retry
 * - no_machine:            the account has no machine at all; offers to connect one, reconnects when one appears
 * - checkout_missing:      the terminal's machine has no checkout of the project; says which, offers a retry
 * - machine_not_answering: the machine is connected but did not open a shell in time; names it, offers a retry
 * - timed_out:             no answer at all within TERMINAL_CONNECT_TIMEOUT_MS; offers a retry
 * - disconnected:          terminal ended or retries exhausted; manual reconnect offered
 */
type TerminalConnectionState =
  | "connecting"
  | "connected"
  | "paused"
  | "reconnecting"
  | "waiting_for_daemon"
  | "waiting_for_directory"
  | "folder_missing"
  | "no_machine"
  | "checkout_missing"
  | "machine_not_answering"
  | "timed_out"
  | "disconnected";

/** The server holds a session for this terminal: its socket carries a shell. */
function hasSession(state: TerminalConnectionState): boolean {
  return state === "connected" || state === "paused";
}

export function Terminal({ sessionId, workingDir, worktreeId, projectId, chatId, active = false, className }: TerminalProps) {
  const terminalRef = useRef<HTMLDivElement>(null);
  const xtermRef = useRef<XTerm | null>(null);
  const wsRef = useRef<WebSocket | null>(null);
  // The current connection's client span (terminalTrace.ts).
  const sessionSpanRef = useRef<TerminalSessionSpan | null>(null);
  const fitAddonRef = useRef<FitAddon | null>(null);
  const reconnectTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const reconnectAttemptsRef = useRef(0);
  const [connectionState, setConnectionState] = useState<TerminalConnectionState>("connecting");
  const connectionStateRef = useRef<TerminalConnectionState>("connecting");
  // Set when the server reports "no daemon connected" for the current attempt.
  const daemonUnavailableRef = useRef(false);
  // Set when the daemon refused this attempt's working directory, and the
  // count of consecutive such refusals (drives the retry delay).
  const workingDirUnavailableRef = useRef(false);
  const workingDirAttemptsRef = useRef(0);
  // Set when the server says this attempt's working directory is gone for good.
  const workingDirMissingRef = useRef(false);
  // Set when the server says the account has no machine at all (code no_machine).
  const noMachineRef = useRef(false);
  // Set when the server says the machine did not answer, or has no checkout;
  // refusalMessage is the server's sentence for the latter.
  const machineNotAnsweringRef = useRef(false);
  const checkoutMissingRef = useRef(false);
  const [refusalMessage, setRefusalMessage] = useState<string | undefined>(undefined);
  // Armed for each connection attempt until the server answers. See
  // TERMINAL_CONNECT_TIMEOUT_MS.
  const connectTimeoutRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  // Armed while the daemon looks offline but has not yet been offline long
  // enough to act on. See DAEMON_OFFLINE_GRACE_DELAY.
  const daemonOfflineGraceTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  // The server said on "init" that it resumes this terminal after its machine
  // reconnects. Never set by a server that predates it.
  const resumableRef = useRef(false);
  // The server itself said "paused", so only its "resumed" ends the pause.
  const pausedByServerRef = useRef(false);
  // Armed while paused. See TERMINAL_RESUME_TIMEOUT_MS.
  const resumeTimeoutRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  // Set when we close a healthy socket ourselves because the daemon went
  // away, so ws.onclose can tell that close apart from a shell exiting.
  const closedForDaemonOfflineRef = useRef(false);
  const connectWebSocketRef = useRef<(() => Promise<(() => void) | undefined>) | null>(null);
  // Armed while a wake-time liveness ping is unanswered.
  const probeTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  // Set when the shell ended on its own (clean close), so a wake does not
  // respawn a shell the user exited.
  const shellExitedRef = useRef(false);
  const lastWakeAtRef = useRef(0);
  const socketCreatedAtRef = useRef(0);
  const updateSessionPID = useTerminalStore((state) => state.updateSessionPID);
  const setDaemonSessionId = useTerminalStore((state) => state.setDaemonSessionId);
  const setSessionMachine = useTerminalStore((state) => state.setSessionMachine);
  const activeSessionId = useTerminalStore((state) => state.activeSessionId);

  const updateConnectionState = useCallback((next: TerminalConnectionState) => {
    connectionStateRef.current = next;
    setConnectionState(next);
  }, []);

  // Daemon connectivity from the shared (deduped, 5s-poll) daemon status
  // query. Used to classify a dropped session as "daemon offline" vs "session
  // dropped", and to reconnect promptly when the daemon comes online instead
  // of hammering the server while it is down. While the status is still
  // loading we assume online — the server's own error is the stronger signal.
  const { activeDaemon, daemons, loading: daemonStatusLoading, refresh: refreshDaemonStatus } = useDaemonStatus();
  // The machine the server sent this terminal to, when the workspace decided
  // it ("init" and machine errors carry it). Named in the overlays, so "this
  // folder no longer exists" says where it was looked for.
  const [reachedMachineId, setReachedMachineId] = useState<string | undefined>(undefined);
  // The server's name for it, for a machine the daemon list has not loaded.
  const [reachedMachineName, setReachedMachineName] = useState<string | undefined>(undefined);
  const reachedListed = reachedMachineId ? daemons.find((d) => d.daemonId === reachedMachineId) : undefined;
  const reachedMachine = reachedMachineId
    ? reachedListed
      ? daemonLabel(reachedListed, reachedMachineId)
      : (reachedMachineName ?? daemonLabel(undefined, reachedMachineId))
    : undefined;
  const refreshDaemonStatusRef = useRef(refreshDaemonStatus);
  refreshDaemonStatusRef.current = refreshDaemonStatus;
  // Once the server has said which machine holds this terminal, that machine's
  // state is the only one that matters: another machine being up keeps nothing
  // here alive, and this one dropping while another stays active must still
  // read as offline. Until then, any connected machine stands in for it.
  const reachedDaemon = reachedMachineId ? daemons.find((d) => d.daemonId === reachedMachineId) : undefined;
  const daemonOnline =
    daemonStatusLoading || (reachedMachineId ? !!reachedDaemon && isAwakeMachine(reachedDaemon) : !!activeDaemon);
  const daemonOnlineRef = useRef(daemonOnline);
  // Offline in the one way a machine comes back from with its shells: its
  // connection dropped. Suspended, starting, failed or removed, it will not.
  const machineMayResume = reachedDaemon?.status === DaemonStatus.DISCONNECTED;
  const machineMayResumeRef = useRef(machineMayResume);
  machineMayResumeRef.current = machineMayResume;

  const clearPause = useCallback(() => {
    pausedByServerRef.current = false;
    if (resumeTimeoutRef.current) {
      clearTimeout(resumeTimeoutRef.current);
      resumeTimeoutRef.current = null;
    }
  }, []);

  // Give up on the session because its machine is offline.
  const closeForDaemonOffline = useCallback(() => {
    clearPause();
    // Close the now-useless socket. It is open to the api-server but
    // the PTY behind it is gone, so anything typed into it is
    // silently dropped. Closing routes us through the existing
    // ws.onclose "daemon offline" branch, which owns the fallback
    // retry timer — so the recovery path here is the same one a real
    // socket drop takes, rather than a second one to keep in sync.
    //
    // The flag tells that branch this close was ours: without it a
    // clean 1000 close would be read as "shell exited" and print
    // "Session ended" into the scrollback.
    closedForDaemonOfflineRef.current = true;
    const ws = wsRef.current;
    if (ws && (ws.readyState === WebSocket.OPEN || ws.readyState === WebSocket.CONNECTING)) {
      ws.close();
    } else {
      // No socket to close (already gone, or we never got one).
      // Show the overlay directly; nothing else will.
      closedForDaemonOfflineRef.current = false;
      updateConnectionState("waiting_for_daemon");
    }
  }, [clearPause, updateConnectionState]);

  const pause = useCallback(() => {
    updateConnectionState("paused");
    if (resumeTimeoutRef.current) return;
    resumeTimeoutRef.current = setTimeout(() => {
      resumeTimeoutRef.current = null;
      if (connectionStateRef.current !== "paused") return;
      logger.info("[Terminal] Paused terminal did not resume in time, giving up on its shell", { sessionId });
      if (!daemonOnlineRef.current) {
        closeForDaemonOffline();
        return;
      }
      // The machine is back and the session is not: open a new shell now.
      updateConnectionState("reconnecting");
      void connectWebSocketRef.current?.();
    }, TERMINAL_RESUME_TIMEOUT_MS);
  }, [closeForDaemonOffline, sessionId, updateConnectionState]);

  const resume = useCallback(() => {
    clearPause();
    if (connectionStateRef.current === "paused") updateConnectionState("connected");
  }, [clearPause, updateConnectionState]);

  useEffect(() => {
    const wasOnline = daemonOnlineRef.current;
    daemonOnlineRef.current = daemonOnline;

    if (
      !wasOnline &&
      daemonOnline &&
      (connectionStateRef.current === "waiting_for_daemon" ||
        connectionStateRef.current === "no_machine")
    ) {
      logger.info("[Terminal] Daemon came online, reconnecting", { sessionId });
      if (reconnectTimerRef.current) {
        clearTimeout(reconnectTimerRef.current);
        reconnectTimerRef.current = null;
      }
      reconnectAttemptsRef.current = 0;
      updateConnectionState("connecting");
      void connectWebSocketRef.current?.();
    }

    // Daemon went away while we were showing a live session.
    //
    // This is the ONLY thing that notices, because the websocket is to the
    // api-server, not to the daemon: when the daemon dies the socket stays
    // open, so ws.onclose never fires and the state machine sits in
    // "connected" forever. The terminal kept rendering a healthy prompt for a
    // machine that was gone, while every other daemon-backed surface — chat,
    // ConnectDaemonModal, DaemonConnectingGate — showed the offline state
    // correctly. Only a refresh, which remounts against an already-offline
    // daemon, ever corrected it.
    //
    // Deliberately debounced rather than immediate: see
    // DAEMON_OFFLINE_GRACE_DELAY. `daemonOnline` is true while status is
    // LOADING by design, so this never fires on the gap before the first poll
    // lands.
    if (wasOnline && !daemonOnline) {
      const state = connectionStateRef.current;
      if (hasSession(state) || state === "connecting") {
        if (!daemonOfflineGraceTimerRef.current) {
          daemonOfflineGraceTimerRef.current = setTimeout(() => {
            daemonOfflineGraceTimerRef.current = null;
            // Re-check both facts at fire time. The daemon may have come back
            // during the grace window, and the session may have ended on its
            // own — in either case there is nothing to tear down.
            if (daemonOnlineRef.current) return;
            const current = connectionStateRef.current;
            if (!hasSession(current) && current !== "connecting") return;

            if (resumableRef.current && machineMayResumeRef.current) {
              pause();
              return;
            }
            logger.info("[Terminal] Daemon went offline, session is dead", { sessionId });
            closeForDaemonOffline();
          }, DAEMON_OFFLINE_GRACE_DELAY);
        }
      }
    } else if (daemonOnline && daemonOfflineGraceTimerRef.current) {
      // Came back inside the grace window — the blip self-healed, leave the
      // live session alone.
      clearTimeout(daemonOfflineGraceTimerRef.current);
      daemonOfflineGraceTimerRef.current = null;
    }

    if (connectionStateRef.current === "paused") {
      if (daemonOnline) {
        // The server never noticed the machine leave: only our list did.
        if (!pausedByServerRef.current) resume();
      } else if (!machineMayResume && !daemonOfflineGraceTimerRef.current) {
        // Suspended or removed while we waited for it.
        closeForDaemonOffline();
      }
    }
  }, [daemonOnline, machineMayResume, sessionId, updateConnectionState, pause, resume, closeForDaemonOffline]);

  // Clear the grace timer on unmount. The main effect's cleanup handles the
  // reconnect timer; this one is owned here.
  useEffect(() => {
    return () => {
      if (daemonOfflineGraceTimerRef.current) {
        clearTimeout(daemonOfflineGraceTimerRef.current);
        daemonOfflineGraceTimerRef.current = null;
      }
      clearPause();
    };
  }, [clearPause]);

  // Main terminal initialization effect - only runs once per sessionId
  useEffect(() => {
    if (!terminalRef.current) return;

    // Effect-scoped disposal flag: each run gets its own, so a stale socket's
    // async close event can never be mistaken for the current run's socket.
    let disposed = false;

    // Fresh run: reset connection bookkeeping (refs survive effect re-runs).
    reconnectAttemptsRef.current = 0;
    daemonUnavailableRef.current = false;
    workingDirUnavailableRef.current = false;
    workingDirMissingRef.current = false;
    noMachineRef.current = false;
    machineNotAnsweringRef.current = false;
    checkoutMissingRef.current = false;
    workingDirAttemptsRef.current = 0;
    shellExitedRef.current = false;
    updateConnectionState("connecting");

    // Latest connect call wins: a call that finds a newer one started while it
    // awaited the auth token drops out instead of opening a second socket.
    let connectSeq = 0;

    const clearConnectTimeout = () => {
      if (connectTimeoutRef.current) {
        clearTimeout(connectTimeoutRef.current);
        connectTimeoutRef.current = null;
      }
    };

    // Get theme colors from CSS variables
    const getColor = (variable: string) => {
      const hsl = getComputedStyle(document.documentElement).getPropertyValue(variable);
      if (!hsl) return '#000000';
      return `hsl(${hsl})`;
    };

    // Check if dark theme by checking background lightness
    const bgHsl = getComputedStyle(document.documentElement).getPropertyValue('--background');
    const isDark = bgHsl ? parseInt(bgHsl.split(' ')[2]) < 50 : false;

    // Create terminal instance with theme-aware colors
    const term = new XTerm({
      // Basic configuration
      fontSize: 12,
      // xterm measures cell width from this string, so it must name the same
      // face the rest of the app uses for code — see MONACO_FONT_FAMILY.
      fontFamily: MONACO_FONT_FAMILY,
      scrollback: 10000,
      rows: 24,
      cols: 80,
      // Input/output configuration - critical for proper terminal behavior
      disableStdin: false,
      // NOTE: convertEol should NOT be used with a real PTY - the PTY handles line ending conversion
      // Using convertEol with a PTY causes input corruption and backspace issues
      // Cursor configuration
      cursorBlink: true,
      cursorStyle: 'block',
      cursorWidth: 1,
      // Interaction
      macOptionIsMeta: true,
      rightClickSelectsWord: true,
      altClickMovesCursor: false,
      // Scrolling
      fastScrollSensitivity: 5,
      scrollSensitivity: 1,
      // Display
      wordSeparator: ' ()[]{}\'"',
      screenReaderMode: false,
      drawBoldTextInBrightColors: true,
      allowTransparency: false,
      // Window configuration
      windowOptions: {
        setWinSizePixels: true,
      },
      // Theme colors
      theme: {
        background: getColor('--background'),
        foreground: getColor('--foreground'),
        cursor: getColor('--primary'),
        cursorAccent: getColor('--background'),
        selectionBackground: getColor('--accent'),
        selectionForeground: getColor('--accent-foreground'),
        // ANSI colors - keeping standard terminal colors but adjusting for theme
        // In light mode, use dark colors for visibility on light backgrounds
        black: isDark ? "#000000" : "#1a1a1a",
        red: isDark ? "#f14c4c" : "#cd3131",
        green: isDark ? "#23d18b" : "#0a6640",
        yellow: isDark ? "#f5f543" : "#8a7400",
        blue: isDark ? getColor('--primary') : "#0451a5",
        magenta: isDark ? getColor('--secondary') : "#8b008b",
        cyan: isDark ? "#29b8db" : "#1a1a1a",
        white: isDark ? "#e5e5e5" : "#1a1a1a",
        brightBlack: isDark ? "#666666" : "#555555",
        brightRed: isDark ? "#f14c4c" : "#cd3131",
        brightGreen: isDark ? "#23d18b" : "#0a6640",
        brightYellow: isDark ? "#f5f543" : "#8a7400",
        brightBlue: isDark ? getColor('--primary') : "#0451a5",
        brightMagenta: isDark ? getColor('--secondary') : "#8b008b",
        brightCyan: isDark ? "#29b8db" : "#1a1a1a",
        brightWhite: isDark ? getColor('--foreground') : "#1a1a1a",
      },
      // Allow proposed API for advanced features
      allowProposedApi: true,
    });

    // Create and load addons
    const fitAddon = new FitAddon();
    const webLinksAddon = new WebLinksAddon();

    term.loadAddon(fitAddon);
    term.loadAddon(webLinksAddon);

    // Open terminal
    term.open(terminalRef.current);

    // Load WebGL addon after opening for better rendering performance
    // Falls back to DOM renderer if WebGL is not available
    try {
      const webglAddon = new WebglAddon();
      webglAddon.onContextLoss(() => {
        webglAddon.dispose();
      });
      term.loadAddon(webglAddon);
    } catch (e) {
      logger.warn('[Terminal] WebGL addon failed to load, using DOM renderer', { error: e });
    }

    // Fit the terminal - retry until container has proper dimensions
    // The terminal container might be hidden initially (display:none from parent)
    let fitAttempts = 0;
    const maxFitAttempts = 20; // Try for up to 2 seconds
    
    const doInitialFit = () => {
      if (disposed) return;
      const container = terminalRef.current;
      if (!container) return;
      
      const rect = container.getBoundingClientRect();
      
      // Check if container is visible and has reasonable dimensions
      if (rect.width < 100 || rect.height < 100) {
        fitAttempts++;
        if (fitAttempts < maxFitAttempts) {
          // Container still hidden or too small, retry
          setTimeout(doInitialFit, 100);
        } else {
          logger.warn('[Terminal] Initial fit timeout - container never became visible', {
            width: rect.width,
            height: rect.height,
            attempts: fitAttempts
          });
        }
        return;
      }
      
      try {
        fitAddon.fit();
        logger.info('[Terminal] Initial fit successful', {
          cols: term.cols,
          rows: term.rows,
          width: rect.width,
          height: rect.height,
          attempts: fitAttempts + 1
        });
      } catch (error) {
        logger.warn('[Terminal] Initial fit failed', { error });
      }
    };
    
    // Start trying to fit after a short delay
    setTimeout(doInitialFit, 100);

    // Attach custom key event handler to allow app shortcuts to work
    term.attachCustomKeyEventHandler((event: KeyboardEvent) => {
      // Check for toggle terminal shortcut (Cmd+J or Ctrl+J)
      if (event.key === 'j' && (event.metaKey || event.ctrlKey) && !event.shiftKey) {
        // Let the event bubble up to be handled by app shortcuts
        return false;
      }

      // Check for new terminal shortcut (Cmd+Shift+J or Ctrl+Shift+J)
      if (event.key === 'j' && (event.metaKey || event.ctrlKey) && event.shiftKey) {
        // Let the event bubble up to be handled by app shortcuts
        return false;
      }

      // Allow all other keys to be handled by xterm
      return true;
    });

    xtermRef.current = term;
    fitAddonRef.current = fitAddon;

    // Connect to WebSocket
    const connectWebSocket = async () => {
      if (disposed) return;
      const seq = ++connectSeq;

      // One connection in flight: any pending retry and any socket this call
      // replaces are retired first. Detached before closing, so the old
      // socket's close cannot schedule a retry of its own — a wake that
      // replaces a dead socket must not leave two connections racing.
      if (reconnectTimerRef.current) {
        clearTimeout(reconnectTimerRef.current);
        reconnectTimerRef.current = null;
      }
      if (probeTimerRef.current) {
        clearTimeout(probeTimerRef.current);
        probeTimerRef.current = null;
      }
      const previous = wsRef.current;
      if (previous) {
        previous.onopen = null;
        previous.onmessage = null;
        previous.onerror = null;
        previous.onclose = null;
        if (previous.readyState === WebSocket.OPEN || previous.readyState === WebSocket.CONNECTING) {
          previous.close();
        }
        wsRef.current = null;
      }
      // Its onclose was detached above, so its span ends here.
      sessionSpanRef.current?.end(undefined, "replaced");
      sessionSpanRef.current = null;

      // Per-attempt evidence: cleared here, set by this attempt's messages.
      daemonUnavailableRef.current = false;
      workingDirUnavailableRef.current = false;
      workingDirMissingRef.current = false;
      noMachineRef.current = false;
      machineNotAnsweringRef.current = false;
      checkoutMissingRef.current = false;
      closedForDaemonOfflineRef.current = false;
      shellExitedRef.current = false;
      resumableRef.current = false;
      clearPause();

      // Bound the whole attempt: the token, the upgrade, and the server's
      // session create. With no answer by then, retire the socket and say so
      // — the terminal used to sit on "Connecting…" for as long as the socket
      // stayed open.
      clearConnectTimeout();
      let attemptTimedOut = false;
      connectTimeoutRef.current = setTimeout(() => {
        connectTimeoutRef.current = null;
        if (disposed || seq !== connectSeq) return;
        attemptTimedOut = true;
        logger.warn("[Terminal] No answer to the terminal connection, giving up on this attempt", {
          sessionId,
          timeoutMs: TERMINAL_CONNECT_TIMEOUT_MS,
        });
        const stuck = wsRef.current;
        if (stuck) {
          stuck.onopen = null;
          stuck.onmessage = null;
          stuck.onerror = null;
          stuck.onclose = null;
          if (stuck.readyState === WebSocket.OPEN || stuck.readyState === WebSocket.CONNECTING) {
            stuck.close();
          }
          wsRef.current = null;
        }
        updateConnectionState("timed_out");
      }, TERMINAL_CONNECT_TIMEOUT_MS);

      // Use the main gRPC base URL for terminal WebSocket connections.
      const baseURL = reliantApiBaseUrl();
      if (!baseURL) {
        clearConnectTimeout();
        logger.error("[Terminal] No gRPC base URL configured, terminal unavailable");
        term.writeln("\r\n\x1b[91mTerminal unavailable — no base URL configured.\x1b[0m");
        updateConnectionState("disconnected");
        return () => {};
      }

      const protocol = baseURL.startsWith("https") ? "wss:" : "ws:";
      const host = baseURL.replace(/^https?:\/\//, "");
      logger.info("[Terminal] Using gRPC base URL for terminal WS", { baseURL });

      // Get auth token. forge sign-in sends none: the base is this page's
      // origin (`/_api/@reliant`, reliantApiBaseUrl), so the session cookie
      // rides the same-origin upgrade, and a token in the URL would only leak
      // into logs.
      let token = "";
      if (!isForgeAuth()) {
        const { data: { session } } = await supabase.auth.getSession();
        token = session?.access_token || "";
      }
      if (disposed || seq !== connectSeq || attemptTimedOut) return () => {};

      const params = new URLSearchParams();
      if (workingDir) params.append("workingDir", workingDir);
      if (worktreeId) params.append("worktreeId", worktreeId);
      if (projectId) params.append("projectId", projectId);
      if (chatId) params.append("chatId", chatId);
      if (token) params.append("token", token);
      // Adds the trace context the server's span continues, and whether this
      // replaces an earlier connection of this terminal.
      const span = startTerminalSessionSpan(params, {
        reconnect: seq > 1,
        projectId,
        worktreeId,
      });

      const wsBase = `${protocol}//${host}/api/v2/terminal/ws`;
      const wsUrl = `${wsBase}?${params.toString()}`;

      // Every query value is redacted: the token, the trace context and the
      // working directory are none of the log's business.
      logger.info("[Terminal] Connecting to WebSocket", { url: redactedTerminalWSURL(wsBase, params) });

      // The packaged desktop app on forge sign-in: its main process holds the
      // session and relays the socket (lib/desktop-terminal-socket.ts).
      const ws = desktopTerminalSocket(params) ?? new WebSocket(wsUrl);
      wsRef.current = ws;
      sessionSpanRef.current = span;
      socketCreatedAtRef.current = Date.now();

      ws.onopen = () => {
        logger.info("[Terminal] WebSocket connected");
        // NOTE: an open socket does not mean the session exists — the server
        // creates the daemon session after the upgrade and confirms it with
        // the "init" message. Marking success (and resetting the backoff
        // counter) here made every failed session-create look like attempt 1,
        // producing a tight retry loop with no backoff while the daemon was
        // offline. Success is handled in the "init" branch below.

        // Send initial resize to sync terminal dimensions
        setTimeout(() => {
          if (fitAddonRef.current && xtermRef.current && ws.readyState === WebSocket.OPEN) {
            ws.send(JSON.stringify({
              type: "resize",
              cols: xtermRef.current.cols,
              rows: xtermRef.current.rows,
            }));
            logger.info("[Terminal] Sent initial resize", {
              cols: xtermRef.current.cols,
              rows: xtermRef.current.rows
            });
          }
        }, 100);
      };

      ws.onmessage = (event) => {
        // Anything from the server proves the connection is alive.
        if (probeTimerRef.current) {
          clearTimeout(probeTimerRef.current);
          probeTimerRef.current = null;
        }
        try {
          // Try to parse as JSON - only handle if it's an object with a type property
          const data = JSON.parse(event.data);

          // Check if it's a structured message (object with type property)
          // This prevents raw characters like digits from being parsed as JSON numbers
          if (data && typeof data === 'object' && typeof data.type === 'string') {
            const reportedMachine = typeof data.daemon_id === "string" && data.daemon_id ? data.daemon_id : undefined;
            const reportedName =
              typeof data.machine_name === "string" && data.machine_name ? data.machine_name : undefined;
            if (reportedMachine) {
              setReachedMachineId(reportedMachine);
              setReachedMachineName(reportedName);
              setSessionMachine(sessionId, reportedMachine, reportedName);
            }
            // The server answered this attempt, one way or the other.
            if (data.type === "init" || data.type === "error") clearConnectTimeout();
            if (data.type === "init") {
              // Session created on the daemon — the connection is healthy.
              // This (not ws.onopen) is the success signal: reset the backoff.
              reconnectAttemptsRef.current = 0;
              daemonUnavailableRef.current = false;
              workingDirAttemptsRef.current = 0;
              resumableRef.current = data.resumable === true;
              span.established();
              updateConnectionState("connected");
              if (data.pid) {
                updateSessionPID(sessionId, data.pid);
                logger.info("[Terminal] Received PID", { sessionId, pid: data.pid });
              }
              // Bind the daemon's session id. Until this lands the store only
              // knows the local id, which cannot close the PTY.
              if (typeof data.session_id === "string" && data.session_id) {
                setDaemonSessionId(sessionId, data.session_id, reportedMachine);
              }
            } else if (data.type === "pong") {
              // Answer to a wake-time liveness ping; handled above.
            } else if (data.type === "paused") {
              logger.info("[Terminal] Paused: the machine's connection dropped", { sessionId });
              pausedByServerRef.current = true;
              pause();
            } else if (data.type === "resumed") {
              logger.info("[Terminal] Resumed in the same shell", { sessionId });
              resume();
            } else if (data.type === "output") {
              term.write(data.data);
            } else if (data.type === "error") {
              if (data.code === TERMINAL_NO_MACHINE_CODE) {
                // No machine at all: waiting for a machine that does not
                // exist would spin forever. The overlay offers to connect
                // one; the daemon-status subscription reconnects when one
                // appears.
                noMachineRef.current = true;
                logger.info("[Terminal] No machine connected to this account", { sessionId });
              } else if (data.code === WORKING_DIR_MISSING_CODE) {
                // Gone for good. Not an error the user caused just now, and
                // not one a retry can fix: the overlay says so and offers to
                // close the tab. The server closes this socket.
                workingDirMissingRef.current = true;
                logger.info("[Terminal] Working directory no longer exists", {
                  sessionId,
                  workingDir,
                  detail: data.data,
                });
              } else if (data.code === WORKING_DIR_UNAVAILABLE_CODE) {
                // The daemon could not start the shell in workingDir because
                // the directory is not on the machine — typically a clone
                // still running. It used to start the shell in $HOME instead.
                // The waiting overlay names the directory; the server closes
                // this socket and ws.onclose schedules the retry.
                workingDirUnavailableRef.current = true;
                logger.info("[Terminal] Working directory not on the machine yet", {
                  sessionId,
                  workingDir,
                  detail: data.data,
                });
              } else if (data.code === MACHINE_NOT_ANSWERING_CODE) {
                // Connected but too busy to open a shell. The overlay names
                // the machine; the user retries when they choose to.
                machineNotAnsweringRef.current = true;
                logger.info("[Terminal] Machine did not answer", { sessionId, machine: reportedMachine });
              } else if (data.code === CHECKOUT_MISSING_CODE) {
                // The project is not on this machine. The server's sentence
                // names the machine and the way out; the overlay shows it.
                checkoutMissingRef.current = true;
                setRefusalMessage(typeof data.data === "string" ? data.data : undefined);
                logger.info("[Terminal] Project not checked out on the terminal's machine", {
                  sessionId,
                  machine: reportedMachine,
                });
              } else if (data.code === SESSION_GONE_CODE) {
                logger.info("[Terminal] The machine no longer has this shell; opening a new one", { sessionId });
              } else if (data.code === DAEMON_UNAVAILABLE_CODE) {
                // "no daemon connected" — expected while the daemon is
                // offline. The waiting overlay owns the messaging; writing a
                // red error per retry was spamming the buffer.
                daemonUnavailableRef.current = true;
                logger.info("[Terminal] Session unavailable: no daemon connected", { sessionId });
              } else {
                term.write(`\r\n\x1b[91mError: ${data.data}\x1b[0m\r\n`);
              }
            } else if (data.type === "exit") {
              term.write(`\r\n\x1b[93m${data.data}\x1b[0m\r\n`);
            }
          } else {
            // Parsed JSON but not a structured message - treat as raw output
            term.write(event.data);
          }
        } catch {
          // Not valid JSON - treat as raw text output
          term.write(event.data);
        }
      };

      ws.onerror = (error) => {
        // onclose always follows and owns the user-visible state; writing
        // "Connection error" here repeated it into the buffer on every retry.
        logger.error("[Terminal] WebSocket error", { error });
      };

      ws.onclose = (event) => {
        logger.info("[Terminal] WebSocket closed", { code: event.code, reason: event.reason });
        span.end(event.code, "closed");

        // Intentionally closed (component unmount / effect re-run): the
        // terminal instance is disposed, do nothing.
        if (disposed) return;
        clearConnectTimeout();
        clearPause();

        // The close answers any pending liveness ping, and its handling below
        // owns the retry.
        if (probeTimerRef.current) {
          clearTimeout(probeTimerRef.current);
          probeTimerRef.current = null;
        }

        // We closed this socket ourselves because the daemon went offline.
        // Checked BEFORE the 1000 branch: our own close() reports code 1000,
        // which would otherwise read as "the shell exited cleanly" and both
        // print "Session ended" into the scrollback and park the terminal in
        // "disconnected" instead of the waiting overlay.
        const closedForDaemonOffline = closedForDaemonOfflineRef.current;
        closedForDaemonOfflineRef.current = false;

        // No machine at all: stop retrying and offer to connect one. A
        // machine connecting is what ends this, and the daemon-status
        // subscription above reconnects when it does.
        if (noMachineRef.current) {
          updateConnectionState("no_machine");
          return;
        }

        // The working directory is gone and will not return: stop. Checked
        // before everything else, for the same reason as the case below.
        if (workingDirMissingRef.current) {
          updateConnectionState("folder_missing");
          return;
        }

        // Not on this machine: a retry cannot put it there. The overlay says
        // what can.
        if (checkoutMissingRef.current) {
          updateConnectionState("checkout_missing");
          return;
        }

        // Connected but too busy to open a shell: say so and wait for the
        // user, rather than ask the saturated machine again on a timer.
        if (machineNotAnsweringRef.current) {
          updateConnectionState("machine_not_answering");
          return;
        }

        // The daemon refused this attempt's working directory. Checked first:
        // it is this attempt's own evidence, and it proves the daemon was
        // reachable, so neither "shell exited" nor "daemon offline" applies.
        // Keep retrying until the directory appears — usually when a clone
        // finishes — so the shell opens where it was asked to.
        if (workingDirUnavailableRef.current) {
          const attempt = workingDirAttemptsRef.current + 1;
          workingDirAttemptsRef.current = attempt;
          const delay = Math.min(
            WORKING_DIR_RETRY_BASE_DELAY * Math.pow(2, attempt - 1),
            WORKING_DIR_RETRY_MAX_DELAY
          );
          if (connectionStateRef.current !== "waiting_for_directory") {
            updateConnectionState("waiting_for_directory");
          }
          reconnectTimerRef.current = setTimeout(() => {
            logger.info("[Terminal] Retrying working directory", { sessionId, workingDir, attempt });
            connectWebSocket();
          }, delay);
          return;
        }

        // Normal exit (e.g. shell exited) — code 1000 means clean close.
        if (event.code === 1000 && !closedForDaemonOffline) {
          term.write("\r\n\x1b[93mSession ended\x1b[0m\r\n");
          shellExitedRef.current = true;
          updateConnectionState("disconnected");
          return;
        }

        // Daemon offline — either the server said "no daemon connected" for
        // this attempt, or the shared daemon status shows nothing connected.
        // Don't burn backoff attempts: show a calm persistent waiting state
        // and let the daemon-status subscription trigger the reconnect, with
        // a slow fallback retry in case that status is stale.
        if (closedForDaemonOffline || daemonUnavailableRef.current || !daemonOnlineRef.current) {
          // Deliberately NOT written into the buffer. Machine availability is
          // transient state, not session output — writing it to the scrollback
          // left "Waiting for daemon to come online..." permanently interleaved
          // with the user's actual shell history, once per episode, and it
          // stayed there long after the machine came back. The overlay says
          // this while it's true and disappears when it isn't.
          if (connectionStateRef.current !== "waiting_for_daemon") {
            updateConnectionState("waiting_for_daemon");
          }
          reconnectTimerRef.current = setTimeout(() => {
            logger.info("[Terminal] Daemon-offline fallback retry", { sessionId });
            connectWebSocket();
          }, DAEMON_OFFLINE_RETRY_DELAY);
          return;
        }

        if (reconnectAttemptsRef.current >= WS_MAX_RECONNECT_ATTEMPTS) {
          term.write("\r\n\x1b[91mConnection lost. Max reconnect attempts reached.\x1b[0m\r\n");
          updateConnectionState("disconnected");
          return;
        }

        const attempt = reconnectAttemptsRef.current + 1;
        reconnectAttemptsRef.current = attempt;
        const baseDelay = Math.min(
          WS_RECONNECT_BASE_DELAY * Math.pow(2, attempt - 1),
          WS_RECONNECT_MAX_DELAY
        );
        // Small jitter so many mounted terminals don't retry in lockstep.
        const delay = Math.round(baseDelay * (0.85 + Math.random() * 0.3));

        // Same reasoning as the waiting-for-machine branch: the overlay owns
        // transient connection state, the buffer holds session output.
        if (connectionStateRef.current !== "reconnecting") {
          updateConnectionState("reconnecting");
        }

        reconnectTimerRef.current = setTimeout(() => {
          logger.info("[Terminal] Reconnecting", { attempt, delay });
          connectWebSocket();
        }, delay);
      };

      return () => {
        if (ws.readyState === WebSocket.OPEN) {
          ws.close();
        }
      };
    };

    // Handle terminal input — use wsRef so reconnects work.
    term.onData((data) => {
      // Nothing is there to receive it, and the server cannot tell.
      if (connectionStateRef.current === "paused") return;
      const currentWs = wsRef.current;
      if (currentWs?.readyState === WebSocket.OPEN) {
        currentWs.send(data);
      }
    });

    // Handle terminal resize — use wsRef so reconnects work.
    const handleResize = () => {
      if (!fitAddonRef.current || !xtermRef.current) return;

      fitAddonRef.current.fit();

      const currentWs = wsRef.current;
      if (currentWs?.readyState === WebSocket.OPEN) {
        currentWs.send(JSON.stringify({
          type: "resize",
          cols: xtermRef.current.cols,
          rows: xtermRef.current.rows,
        }));
      }
    };

    // Setup resize observer (once per mount)
    const resizeObserver = new ResizeObserver(handleResize);
    if (terminalRef.current) {
      resizeObserver.observe(terminalRef.current);
    }

    connectWebSocketRef.current = connectWebSocket;

    let wsCleanup: (() => void) | undefined;
    connectWebSocket().then(fn => { wsCleanup = fn; });

    // Cleanup
    return () => {
      logger.info("[Terminal] Cleaning up terminal");
      disposed = true;

      if (reconnectTimerRef.current) {
        clearTimeout(reconnectTimerRef.current);
        reconnectTimerRef.current = null;
      }
      if (probeTimerRef.current) {
        clearTimeout(probeTimerRef.current);
        probeTimerRef.current = null;
      }
      clearConnectTimeout();

      resizeObserver.disconnect();

      if (wsCleanup) {
        wsCleanup();
      }

      if (wsRef.current?.readyState === WebSocket.OPEN) {
        wsRef.current.close();
      }
      sessionSpanRef.current?.end(undefined, "unmounted");
      sessionSpanRef.current = null;

      term.dispose();
      // Nothing may reach the disposed terminal through the refs: the refit
      // and resize paths check them before calling fit().
      if (xtermRef.current === term) xtermRef.current = null;
      if (fitAddonRef.current === fitAddon) fitAddonRef.current = null;
    };
  }, [sessionId, workingDir, worktreeId, projectId, chatId, updateSessionPID, setDaemonSessionId, setSessionMachine, updateConnectionState, clearPause, pause, resume]); // updateConnectionState and the pause callbacks are stable

  // The page came back from sleep, a background stretch, or an offline spell.
  //
  // Waiting out the ordinary machinery after a long sleep took ~2 minutes in
  // prod: the browser kept a dead socket OPEN until TCP noticed, a stale daemon
  // status sent the retry down the 30s path, and a long absence spent the whole
  // attempt budget so only a manual Reconnect was left. A wake is new evidence
  // that supersedes all three, so it resets the budget and reconnects at once.
  // A socket that still reads OPEN is asked to prove it (the server answers a
  // "ping" with a "pong") and replaced if it stays silent.
  useEffect(() => {
    const resetBudget = () => {
      reconnectAttemptsRef.current = 0;
      workingDirAttemptsRef.current = 0;
      daemonUnavailableRef.current = false;
      workingDirUnavailableRef.current = false;
      workingDirMissingRef.current = false;
      noMachineRef.current = false;
      machineNotAnsweringRef.current = false;
      checkoutMissingRef.current = false;
    };

    const reconnectNow = (reason: string) => {
      logger.info("[Terminal] Page woke, reconnecting now", { sessionId, reason });
      lastWakeAtRef.current = Date.now();
      // The daemon list may be as stale as the socket; its flip back to
      // online reconnects too, and a second connect only supersedes this one.
      refreshDaemonStatusRef.current?.();
      resetBudget();
      updateConnectionState(hasSession(connectionStateRef.current) ? "reconnecting" : "connecting");
      void connectWebSocketRef.current?.();
    };

    return pageActivity().onResume(({ reason }) => {
      const state = connectionStateRef.current;
      if (state === "folder_missing" || shellExitedRef.current) return;
      if (probeTimerRef.current) return; // already checking

      const ws = wsRef.current;
      if (hasSession(state) && ws?.readyState === WebSocket.OPEN) {
        // Anything the server sends clears probeTimerRef (ws.onmessage), so
        // a timer that fires saw nothing at all for WAKE_PROBE_TIMEOUT.
        const probe = (attempt: number) => {
          ws.send(JSON.stringify({ type: "ping" }));
          probeTimerRef.current = setTimeout(() => {
            probeTimerRef.current = null;
            if (!hasSession(connectionStateRef.current) || wsRef.current !== ws) return;
            if (attempt < WAKE_PROBE_ATTEMPTS && ws.readyState === WebSocket.OPEN) {
              logger.warn("[Terminal] Liveness ping unanswered after wake, asking again", {
                sessionId,
                reason,
                attempt,
              });
              probe(attempt + 1);
              return;
            }
            logger.warn("[Terminal] Liveness ping unanswered after wake, replacing socket", {
              sessionId,
              reason,
              attempts: attempt,
            });
            reconnectNow(reason);
          }, WAKE_PROBE_TIMEOUT);
        };
        probe(1);
        return;
      }

      const now = Date.now();
      if (now - lastWakeAtRef.current < WAKE_DEDUPE_WINDOW) return;
      if (ws?.readyState === WebSocket.CONNECTING && now - socketCreatedAtRef.current < WAKE_CONNECT_GRACE) return;
      reconnectNow(reason);
    });
  }, [sessionId, updateConnectionState]);

  // Listen for theme changes and update terminal colors
  useEffect(() => {
    if (!xtermRef.current) return;

    const updateTheme = () => {
      if (!xtermRef.current) return;

      const getColor = (variable: string) => {
        const hsl = getComputedStyle(document.documentElement).getPropertyValue(variable);
        if (!hsl) return '#000000';
        return `hsl(${hsl})`;
      };

      const bgHsl = getComputedStyle(document.documentElement).getPropertyValue('--background');
      const isDark = bgHsl ? parseInt(bgHsl.split(' ')[2]) < 50 : false;

      xtermRef.current.options.theme = {
        background: getColor('--background'),
        foreground: getColor('--foreground'),
        cursor: getColor('--primary'),
        cursorAccent: getColor('--background'),
        selectionBackground: getColor('--accent'),
        selectionForeground: getColor('--accent-foreground'),
        // In light mode, use dark colors for visibility on light backgrounds
        black: isDark ? "#000000" : "#1a1a1a",
        red: isDark ? "#f14c4c" : "#cd3131",
        green: isDark ? "#23d18b" : "#0a6640",
        yellow: isDark ? "#f5f543" : "#8a7400",
        blue: isDark ? getColor('--primary') : "#0451a5",
        magenta: isDark ? getColor('--secondary') : "#8b008b",
        cyan: isDark ? "#29b8db" : "#1a1a1a",
        white: isDark ? "#e5e5e5" : "#1a1a1a",
        brightBlack: isDark ? "#666666" : "#555555",
        brightRed: isDark ? "#f14c4c" : "#cd3131",
        brightGreen: isDark ? "#23d18b" : "#0a6640",
        brightYellow: isDark ? "#f5f543" : "#8a7400",
        brightBlue: isDark ? getColor('--primary') : "#0451a5",
        brightMagenta: isDark ? getColor('--secondary') : "#8b008b",
        brightCyan: isDark ? "#29b8db" : "#1a1a1a",
        brightWhite: isDark ? getColor('--foreground') : "#1a1a1a",
      };
    };

    // Update theme on mount
    updateTheme();

    // Listen for theme changes via MutationObserver on documentElement's attributes
    const observer = new MutationObserver((mutations) => {
      mutations.forEach((mutation) => {
        if (mutation.type === 'attributes' && 
            (mutation.attributeName === 'class' || mutation.attributeName === 'data-color-scheme')) {
          updateTheme();
        }
      });
    });

    observer.observe(document.documentElement, {
      attributes: true,
      attributeFilter: ['class', 'data-color-scheme']
    });

    return () => {
      observer.disconnect();
    };
  }, []);

  // Clear Terminal (the clearTerminal shortcut: Cmd+Shift+L in the terminal,
  // or the desktop menu item from anywhere) — only the active session clears.
  useEffect(() => {
    const handleClear = () => {
      // Only clear if this is the active terminal session
      if (sessionId === activeSessionId && xtermRef.current) {
        xtermRef.current.clear();
        logger.debug('[Terminal] Cleared terminal via keyboard shortcut', { sessionId });
      }
    };

    window.addEventListener('clear-active-terminal', handleClear);
    return () => window.removeEventListener('clear-active-terminal', handleClear);
  }, [sessionId, activeSessionId]);

  // Take the cursor when the user asked for the terminal, and only then.
  //
  // This used to focus whenever the session became active — including the
  // session the panel creates by itself when a new workspace's checkout lands,
  // which took the cursor out of the composer mid-sentence. Requests now come
  // only from user actions (TerminalFocusRequest in terminalStore). One made
  // before this terminal existed is claimed when it mounts, and the store
  // declines it if the user has moved on since.
  const focusRequest = useTerminalStore((state) => state.focusRequest);
  const claimFocusRequest = useTerminalStore((state) => state.claimFocusRequest);
  useEffect(() => {
    if (!active || !focusRequest || !xtermRef.current) return;
    if (claimFocusRequest(focusRequest.id)) {
      xtermRef.current.focus();
      logger.debug('[Terminal] Focused on request', { sessionId });
    }
  }, [active, focusRequest, claimFocusRequest, sessionId]);

  // Listen for terminal container changes and refit
  useEffect(() => {
    // Delayed refits must not outlive the terminal: after unmount they would
    // call fit() on a disposed xterm and log after the component is gone.
    const refitTimers: ReturnType<typeof setTimeout>[] = [];
    const handleContainerChange = () => {
      if (fitAddonRef.current && xtermRef.current) {
        // Try fitting immediately and with delays
        const tryFit = () => {
          if (fitAddonRef.current) {
            try {
              fitAddonRef.current.fit();
              logger.debug('[Terminal] Refitted terminal after container change', { sessionId });
            } catch (error) {
              logger.warn('[Terminal] Failed to refit terminal', { sessionId, error });
            }
          }
        };

        tryFit();
        refitTimers.push(setTimeout(tryFit, 50), setTimeout(tryFit, 150));
      }
    };

    const handleResize = () => {
      if (fitAddonRef.current && xtermRef.current) {
        try {
          fitAddonRef.current.fit();
        } catch (error) {
          logger.error('[Terminal] Failed to refit terminal', { error });
          // Ignore errors during resize
        }
      }
    };

    window.addEventListener('terminal-container-changed', handleContainerChange);
    window.addEventListener('resize', handleResize);

    return () => {
      window.removeEventListener('terminal-container-changed', handleContainerChange);
      window.removeEventListener('resize', handleResize);
      refitTimers.forEach(clearTimeout);
    };
  }, [sessionId]);

  // Listen for sidebar dimension changes and refit terminal
  const sidebarWidth = useSidebarStore((state) => state.width);
  const diffHeightPercent = useSidebarStore((state) => state.diffHeightPercent);

  useEffect(() => {
    if (fitAddonRef.current && xtermRef.current) {
      const tryFit = () => {
        if (fitAddonRef.current) {
          try {
            fitAddonRef.current.fit();
            logger.debug('[Terminal] Refitted after sidebar resize', { sessionId, sidebarWidth, diffHeightPercent });
          } catch (error) {
            logger.warn('[Terminal] Failed to refit after sidebar resize', { sessionId, error });
          }
        }
      };

      // Delay to ensure DOM has updated. Cleared on unmount or the next
      // resize, so a refit never runs against a disposed terminal.
      const timers = [setTimeout(tryFit, 50), setTimeout(tryFit, 150)];
      return () => timers.forEach(clearTimeout);
    }
  }, [sessionId, sidebarWidth, diffHeightPercent]);

  const handleReconnectClick = useCallback(() => {
    if (reconnectTimerRef.current) {
      clearTimeout(reconnectTimerRef.current);
      reconnectTimerRef.current = null;
    }
    reconnectAttemptsRef.current = 0;
    daemonUnavailableRef.current = false;
    workingDirUnavailableRef.current = false;
    workingDirMissingRef.current = false;
    noMachineRef.current = false;
    machineNotAnsweringRef.current = false;
    checkoutMissingRef.current = false;
    setRefusalMessage(undefined);
    workingDirAttemptsRef.current = 0;
    updateConnectionState("connecting");
    void connectWebSocketRef.current?.();
  }, [updateConnectionState]);

  const killSession = useTerminalStore((state) => state.killSession);
  const handleCloseClick = useCallback(() => killSession(sessionId), [killSession, sessionId]);

  // The terminal keeps its own websocket backoff (that's a connection concern),
  // but the words shown while a machine is down come from the shared policy —
  // so a booting machine reads the same here as in the file tree and chat.
  // Retry is left to the existing DAEMON_OFFLINE_RETRY_DELAY timer and the
  // daemon-status subscription; passing no onRetry avoids a second reconnect
  // loop racing the first. The words are about the machine the server sent
  // this terminal to, once it has said which.
  const daemonWait = useDaemonWait({
    waiting: connectionState === "waiting_for_daemon",
    daemonId: reachedMachineId,
  });

  return (
    <div className={cn("relative w-full h-full", className)}>
      {/* `isolate` keeps xterm's own z-indices inside xterm. Its WebGL
          renderer stacks a transparent, full-size `xterm-link-layer` canvas at
          z-index 2; without a stacking context here that canvas competes with
          the overlays below and wins, so every card rendered on top of the
          terminal was visible but swallowed clicks — "Try again", "Manage
          machines" and "Reconnect" all did nothing. */}
      <div
        ref={terminalRef}
        className="isolate w-full h-full"
      />
      {/* One layer for every transient connection card. It centres by filling
          the terminal rather than by `left-1/2`, which only left the card half
          the panel's width to lay out in and wrapped the copy a word per line.
          It ignores the pointer itself so a card over a live session doesn't
          block selecting or scrolling the rest of the scrollback; each card
          opts back in. */}
      {connectionState !== "connected" && (
        <div
          className={cn(
            "pointer-events-none absolute inset-0 flex items-center justify-center p-4",
            // The paused card fits itself to the terminal's height.
            connectionState === "paused" && "[container-type:size]",
          )}
        >
          {connectionState === "connecting" && (
            <div
              className="pointer-events-auto flex items-center gap-2 rounded-lg border border-border bg-card px-4 py-3 font-mono text-xs text-foreground shadow-lg"
              role="status"
              aria-live="polite"
            >
              <Loader2 className="h-3.5 w-3.5 animate-spin text-muted-foreground" aria-hidden="true" />
              {reachedMachine ? `Connecting to terminal on ${reachedMachine}...` : "Connecting to terminal..."}
            </div>
          )}
          {connectionState === "paused" && (
            <div
              className="pointer-events-auto flex min-w-0 max-w-md flex-col items-center gap-2 rounded-lg border border-border bg-card px-4 py-3 text-center text-foreground shadow-lg"
              role="status"
              aria-live="polite"
            >
              <span className="flex items-center gap-2 text-ui font-medium">
                <Loader2 className="h-3.5 w-3.5 animate-spin text-muted-foreground" aria-hidden="true" />
                Terminal paused
              </span>
              {/* A short panel keeps its output in view and shows the title alone.
                  Tailwind's container variants are width only. */}
              <span className="break-words text-ui text-muted-foreground [@container(max-height:180px)]:sr-only">
                {reachedMachine ?? "Your machine"} is reconnecting. Typing is off until it&rsquo;s back, and your shell
                picks up where it left off.
              </span>
            </div>
          )}
          {connectionState === "machine_not_answering" && (
            <div
              className="pointer-events-auto flex max-w-md flex-col items-center gap-2 rounded-lg border border-border bg-card px-4 py-3 text-center text-foreground shadow-lg"
              role="alert"
            >
              <span className="text-xs font-medium">
                {reachedMachine ? `${reachedMachine} isn't answering` : "The machine isn't answering"}
              </span>
              <span className="text-xs text-muted-foreground">
                It&rsquo;s connected but didn&rsquo;t open a shell in time, so it may be overloaded. Try again once
                it has caught up.
              </span>
              <button
                onClick={handleReconnectClick}
                className="px-3 py-1.5 text-xs font-medium rounded-md bg-primary text-primary-foreground hover:bg-primary/90 transition-colors"
              >
                Try again
              </button>
            </div>
          )}
          {connectionState === "timed_out" && (
            <div
              className="pointer-events-auto flex max-w-md flex-col items-center gap-2 rounded-lg border border-border bg-card px-4 py-3 text-center text-foreground shadow-lg"
              role="alert"
            >
              <span className="text-xs font-medium">Couldn&rsquo;t open the terminal</span>
              <span className="text-xs text-muted-foreground">
                No answer from {reachedMachine ?? "the server"} after {TERMINAL_CONNECT_TIMEOUT_MS / 1000} seconds.
              </span>
              <button
                onClick={handleReconnectClick}
                className="px-3 py-1.5 text-xs font-medium rounded-md bg-primary text-primary-foreground hover:bg-primary/90 transition-colors"
              >
                Try again
              </button>
            </div>
          )}
          {connectionState === "checkout_missing" && (
            <div
              className="pointer-events-auto flex max-w-md flex-col items-center gap-2 rounded-lg border border-border bg-card px-4 py-3 text-center text-foreground shadow-lg"
              role="alert"
            >
              <span className="text-xs font-medium">
                {reachedMachine ? `This project isn't on ${reachedMachine}` : "This project isn't on this machine"}
              </span>
              {refusalMessage && <span className="text-xs text-muted-foreground">{refusalMessage}</span>}
              <div className="flex gap-2">
                <button
                  onClick={handleReconnectClick}
                  className="px-3 py-1.5 text-xs font-medium rounded-md border border-border bg-background hover:bg-accent transition-colors"
                >
                  Try again
                </button>
                <button
                  onClick={handleCloseClick}
                  className="px-3 py-1.5 text-xs font-medium rounded-md bg-primary text-primary-foreground hover:bg-primary/90 transition-colors"
                >
                  Close terminal
                </button>
              </div>
            </div>
          )}
          {connectionState === "reconnecting" && (
            <div
              className="pointer-events-auto flex items-center gap-2 rounded-lg border border-border bg-card px-4 py-3 font-mono text-xs text-foreground shadow-lg"
              role="status"
              aria-live="polite"
            >
              <Loader2 className="h-3.5 w-3.5 animate-spin text-muted-foreground" aria-hidden="true" />
              Reconnecting...
            </div>
          )}
          {connectionState === "waiting_for_daemon" && daemonWait.state && (
            <DaemonWaitState
              state={daemonWait.state}
              variant="overlay"
              secondary
              onRetry={handleReconnectClick}
              extraAction={
                // The machine the server sent this terminal to will not come
                // back while the user's other machine with the project is up
                // (a laptop that registered again as a new machine): offer
                // moving the chat there, then reconnect.
                chatId && projectId && reachedMachineId ? (
                  <MoveChatToMachineButton
                    chatId={chatId}
                    projectId={projectId}
                    worktreeId={worktreeId}
                    fromDaemonId={reachedMachineId}
                    onMoved={handleReconnectClick}
                  />
                ) : undefined
              }
              className="pointer-events-auto"
            />
          )}
          {connectionState === "waiting_for_directory" && (
            <div
              className="pointer-events-auto flex max-w-md flex-col items-center gap-2 rounded-lg border border-border bg-card px-4 py-3 text-center text-foreground shadow-lg"
              role="status"
              aria-live="polite"
            >
              <span className="flex items-center gap-2 text-xs font-medium">
                <Loader2 className="h-3.5 w-3.5 animate-spin text-muted-foreground" aria-hidden="true" />
                Waiting for this folder
              </span>
              {workingDir && (
                <code className="break-all font-mono text-xs text-muted-foreground">{workingDir}</code>
              )}
              <span className="text-xs text-muted-foreground">
                It doesn&rsquo;t exist on {reachedMachine ?? "this machine"} yet. If the project is still cloning, the
                terminal opens here as soon as it&rsquo;s ready.
              </span>
              <button
                onClick={handleReconnectClick}
                className="px-3 py-1.5 text-xs font-medium rounded-md border border-border bg-background hover:bg-accent transition-colors"
              >
                Try now
              </button>
            </div>
          )}
          {connectionState === "no_machine" && (
            // No onMachineConnected: the daemon-status effect above already
            // reconnects from this state when a machine appears.
            <NoMachineState
              variant="overlay"
              purpose="open a terminal"
              className="pointer-events-auto"
            />
          )}
          {connectionState === "folder_missing" && (
            <div
              className="pointer-events-auto flex max-w-md flex-col items-center gap-2 rounded-lg border border-border bg-card px-4 py-3 text-center text-foreground shadow-lg"
              role="status"
            >
              <span className="text-xs font-medium">This folder no longer exists</span>
              {workingDir && (
                <code className="break-all font-mono text-xs text-muted-foreground">{workingDir}</code>
              )}
              <span className="text-xs text-muted-foreground">
                {reachedMachine ? (
                  <>
                    It isn&rsquo;t on {reachedMachine}, where this workspace lives: it was archived or
                    removed there, so this terminal can&rsquo;t reopen.
                  </>
                ) : (
                  <>
                    Its workspace was archived or removed from the machine, so this terminal can&rsquo;t
                    reopen here.
                  </>
                )}
              </span>
              <button
                onClick={handleCloseClick}
                className="px-3 py-1.5 text-xs font-medium rounded-md bg-primary text-primary-foreground hover:bg-primary/90 transition-colors"
              >
                Close terminal
              </button>
            </div>
          )}
          {connectionState === "disconnected" && (
            <div className="pointer-events-auto flex flex-col items-center gap-2 rounded-lg border border-border bg-card px-4 py-3 text-foreground shadow-lg">
              <span className="font-mono text-xs text-muted-foreground">Terminal disconnected</span>
              <button
                onClick={handleReconnectClick}
                className="px-3 py-1.5 text-xs font-medium rounded-md bg-primary text-primary-foreground hover:bg-primary/90 transition-colors"
              >
                Reconnect
              </button>
            </div>
          )}
        </div>
      )}
    </div>
  );
}