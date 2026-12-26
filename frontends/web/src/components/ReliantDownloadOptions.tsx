import { useEffect, useMemo, useState } from "react";
import { ChevronDown, ChevronRight } from "lucide-react";

import { trackEvent } from "@/lib/analytics";
import { cn } from "@/lib/utils";
import { HOMEBREW_CASK_INSTALL } from "@/lib/cli-commands";
import { loadConfig } from "@/lib/config_gen";
import { CommandBlock } from "@/components/CommandBlock";
import { SetupHelp } from "@/components/SetupHelp";

/**
 * "How do I get Reliant onto this machine?" — the single answer, shared by
 * every surface that has to ask.
 *
 * This was previously inlined in SelfHostedDaemonConnect, so the OAuth helper
 * panel (which asks the very same question when `reliant auth serve` is not
 * running) could only offer the Homebrew one-liner. That is wrong on Windows
 * and Linux, where there is no Homebrew and the panel offered no alternative —
 * a dead end on the only screen that could unblock the user.
 *
 * The arch detection is worth keeping in one place too: it is a two-stage
 * guess (synchronous `navigator.platform`, then an async refinement) that is
 * easy to get subtly wrong, and duplicating it would mean two components
 * disagreeing about which build a Mac should get. A Mac whose chip the browser
 * will not tell us is offered both builds: the wrong one does not run.
 */

const DOWNLOAD_BASE = loadConfig().DOWNLOAD_BASE_URL;

export type DetectedOS =
  | "mac-arm64"
  | "mac-x64"
  /** A Mac whose chip the browser does not say. */
  | "mac-unknown"
  | "windows"
  | "windows-arm64"
  | "linux"
  | "linux-arm64"
  | "unknown";

interface DownloadLink {
  label: string;
  url: string;
  os: DetectedOS;
}

const DOWNLOAD_LINKS: DownloadLink[] = [
  {
    label: "Mac (Apple Silicon)",
    url: `${DOWNLOAD_BASE}/Reliant-latest-mac-arm64.dmg`,
    os: "mac-arm64",
  },
  {
    label: "Mac (Intel)",
    url: `${DOWNLOAD_BASE}/Reliant-latest-mac-x64.dmg`,
    os: "mac-x64",
  },
  {
    label: "Windows x64",
    url: `${DOWNLOAD_BASE}/Reliant-latest-win-x64.exe`,
    os: "windows",
  },
  {
    label: "Windows ARM64",
    url: `${DOWNLOAD_BASE}/Reliant-latest-win-arm64.exe`,
    os: "windows-arm64",
  },
  {
    label: "Linux x86_64",
    url: `${DOWNLOAD_BASE}/Reliant-latest-linux-x86_64.AppImage`,
    os: "linux",
  },
  {
    label: "Linux ARM64",
    url: `${DOWNLOAD_BASE}/Reliant-latest-linux-arm64.AppImage`,
    os: "linux-arm64",
  },
  {
    label: "Linux .deb (Debian/Ubuntu, x86_64)",
    url: `${DOWNLOAD_BASE}/Reliant-latest-linux-amd64.deb`,
    os: "linux",
  },
  {
    label: "Linux .deb (Debian/Ubuntu, ARM64)",
    url: `${DOWNLOAD_BASE}/Reliant-latest-linux-arm64.deb`,
    os: "linux-arm64",
  },
];

export function isMac(os: DetectedOS): boolean {
  return os === "mac-arm64" || os === "mac-x64" || os === "mac-unknown";
}

export function isLinux(os: DetectedOS): boolean {
  return os === "linux" || os === "linux-arm64";
}

/** Homebrew casks are macOS-only, and we publish no Linux cask. */
export function supportsHomebrewCask(os: DetectedOS): boolean {
  return isMac(os);
}

// Synchronous best-guess from `navigator.platform`, refined asynchronously
// below. CPU arch cannot be read synchronously: Chromium's
// `userAgentData.architecture` is a high-entropy hint behind an async call,
// Safari has no `userAgentData` at all, and `navigator.platform` reports
// "MacIntel" on Apple Silicon for web-compat reasons.
function getInitialOS(): DetectedOS {
  const platform = navigator.platform;
  // A phone, tablet or Chromebook runs none of these builds, though its
  // platform string reads like one that does (an iPad says it is a Mac).
  if (/Android|iPhone|iPad|CrOS/.test(navigator.userAgent)) return "unknown";
  if (/Mac/i.test(platform)) {
    return navigator.maxTouchPoints > 1 ? "unknown" : "mac-unknown";
  }
  if (/Win/i.test(platform)) return "windows";
  if (/Linux/i.test(platform)) {
    return /aarch64|arm/i.test(platform) ? "linux-arm64" : "linux";
  }
  return "unknown";
}

type UserAgentDataLike = {
  getHighEntropyValues?: (
    hints: string[],
  ) => Promise<{ architecture?: string }>;
};

async function hintedArchitecture(): Promise<string | undefined> {
  const uaData = (
    navigator as Navigator & { userAgentData?: UserAgentDataLike }
  ).userAgentData;
  if (!uaData?.getHighEntropyValues) return undefined;
  try {
    return (await uaData.getHighEntropyValues(["architecture"])).architecture;
  } catch {
    return undefined;
  }
}

// Safari and Firefox: the unmasked WebGL renderer. Only an answer that names a
// chip counts. Safari says "Apple GPU" on every Mac, Intel ones included, so
// that one says nothing.
function macFromRenderer(): DetectedOS {
  try {
    const canvas = document.createElement("canvas");
    const gl =
      (canvas.getContext("webgl") as WebGLRenderingContext | null) ??
      (canvas.getContext("experimental-webgl") as WebGLRenderingContext | null);
    const ext = gl?.getExtension("WEBGL_debug_renderer_info");
    if (gl && ext) {
      const renderer = gl.getParameter(ext.UNMASKED_RENDERER_WEBGL) as string;
      if (/Intel|AMD|Radeon/i.test(renderer)) return "mac-x64";
      if (/Apple M\d/i.test(renderer)) return "mac-arm64";
    }
  } catch {
    // ignore — the chip stays unknown
  }
  return "mac-unknown";
}

async function refineArch(os: DetectedOS): Promise<DetectedOS> {
  if (os === "unknown") return os;
  const architecture = await hintedArchitecture();
  if (os === "windows") return architecture === "arm" ? "windows-arm64" : os;
  if (os === "linux") return architecture === "arm" ? "linux-arm64" : os;
  if (os !== "mac-unknown") return os;
  if (architecture === "arm") return "mac-arm64";
  if (architecture === "x86") return "mac-x64";
  return macFromRenderer();
}

/** Detects this machine's OS/arch, refining the processor asynchronously. */
export function useDetectedOS(): DetectedOS {
  const [detectedOS, setDetectedOS] = useState<DetectedOS>(getInitialOS);

  useEffect(() => {
    let cancelled = false;
    void refineArch(detectedOS).then((refined) => {
      if (!cancelled) setDetectedOS(refined);
    });
    return () => {
      cancelled = true;
    };
    // Mount only: it refines the first guess, once.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  return detectedOS;
}

/**
 * Which terminal app to name, and how to tell someone to open it.
 *
 * "Run this command" over a code block silently assumes the reader knows they
 * need a terminal, that their OS ships one, and how to open it. That is where
 * a non-developer stops, and it was the only instruction on those screens
 * with nothing attached to it.
 *
 * This lives beside `useDetectedOS` because it is the same platform question,
 * and because BOTH surfaces that print a command need it — the self-hosted
 * daemon panel and the OAuth helper. Wrong-OS guidance is worse than none, so
 * an unknown platform gets generic wording rather than a guess.
 */
export function describeTerminal(os: DetectedOS): {
  name: string;
  howToOpen: string;
} {
  if (os === "windows" || os === "windows-arm64") {
    return {
      name: "PowerShell",
      howToOpen:
        "Open PowerShell — press Win, type “PowerShell”, and press Enter.",
    };
  }
  if (isMac(os)) {
    return {
      name: "Terminal",
      howToOpen:
        "Open Terminal — press ⌘ + Space, type “Terminal”, and press Enter.",
    };
  }
  if (isLinux(os)) {
    return {
      name: "your terminal",
      howToOpen:
        "Open your terminal — on most desktops that is Ctrl + Alt + T, or search your apps for “Terminal”.",
    };
  }
  return {
    name: "a terminal",
    howToOpen: "Open a terminal window on that machine.",
  };
}

export interface ReliantDownloadOptionsProps {
  /** Compact sizing for dense cards (onboarding, modals). */
  size?: "default" | "compact";
  className?: string;
  /**
   * Start folded behind a "Show download instructions" toggle.
   *
   * For surfaces that have EVIDENCE Reliant is already on a machine — the
   * user is reading this inside the desktop app, the `reliant` CLI is on
   * PATH, or their account already has a daemon registered. Telling someone
   * to download the thing they are currently running is noise, and it is the
   * first thing on the screen, so it pushes the step they actually need
   * below the fold.
   *
   * It FOLDS rather than disappearing because the evidence is about a
   * machine, not about the user: someone setting up a second laptop or a
   * server still needs these links, and they are reading this page from the
   * machine that is already set up.
   */
  defaultCollapsed?: boolean;
  /** Line shown beside the toggle while collapsed, explaining the fold. */
  collapsedNote?: string;
  /** The enclosing setup panel puts installation explanations in its More help. */
  hideHelp?: boolean;
  /** A download was started: a surface waiting for the machine starts over. */
  onDownload?: () => void;
  /** What the person is setting up, for the `machine_download_clicked` event. */
  purpose?: "connect_computer" | "ai_sign_in";
}

/** How someone finds out which Mac they have, in the words on their screen. */
const WHICH_MAC =
  "Not sure which? Open the Apple menu, then About This Mac. “Chip: Apple” means Apple Silicon; “Processor: Intel” means Intel.";

/**
 * Platform-detected download button, an "Other downloads" disclosure with
 * every build, and — on macOS only — the Homebrew one-liner as a secondary
 * path. A Mac of unknown chip gets both Mac builds; an unknown platform gets
 * every build.
 */
export function ReliantDownloadOptions({
  size = "default",
  className,
  defaultCollapsed = false,
  collapsedNote,
  hideHelp = false,
  onDownload,
  purpose = "connect_computer",
}: ReliantDownloadOptionsProps) {
  const downloaded = (link: DownloadLink) => {
    trackEvent("machine_download_clicked", { os: link.os, purpose });
    onDownload?.();
  };
  const detectedOS = useDetectedOS();
  const [showOtherPlatforms, setShowOtherPlatforms] = useState(false);
  const compact = size === "compact";

  // `defaultCollapsed` arrives LATE on the surfaces that matter: the Electron
  // CLI probe and ListDaemons both resolve after first paint, so a plain
  // `useState(defaultCollapsed)` would snapshot "expanded" and never fold.
  // Deriving it instead lets a late signal fold the block, while an explicit
  // click wins permanently — the user cannot be collapsed out of a panel they
  // just opened.
  const [expandedOverride, setExpandedOverride] = useState<boolean | null>(
    null,
  );
  const expanded = expandedOverride ?? !defaultCollapsed;

  // One build for a known machine, both Mac builds when the chip is unknown.
  const primaryDownloads = useMemo(
    () =>
      detectedOS === "mac-unknown"
        ? DOWNLOAD_LINKS.filter((link) => link.os === "mac-arm64" || link.os === "mac-x64")
        : DOWNLOAD_LINKS.filter((link) => link.os === detectedOS).slice(0, 1),
    [detectedOS],
  );
  const otherDownloads = useMemo(
    () => DOWNLOAD_LINKS.filter((link) => !primaryDownloads.includes(link)),
    [primaryDownloads],
  );

  if (!expanded) {
    return (
      <div className={cn("space-y-1.5", className)}>
        <button
          type="button"
          onClick={() => setExpandedOverride(true)}
          className="inline-flex min-h-[44px] items-center gap-1.5 text-xs font-medium text-primary-ink underline-offset-2 hover:underline"
        >
          <ChevronRight className="h-3.5 w-3.5" />
          Show download instructions
        </button>
        {!hideHelp && collapsedNote && <SetupHelp label="Download help"><p>{collapsedNote}</p></SetupHelp>}
      </div>
    );
  }

  return (
    <div className={cn("space-y-3", className)}>
      {defaultCollapsed && (
        <button
          type="button"
          onClick={() => setExpandedOverride(false)}
          className="inline-flex min-h-[44px] items-center gap-1.5 text-xs font-medium text-muted-foreground transition-colors hover:text-foreground"
        >
          <ChevronDown className="h-3.5 w-3.5" />
          Hide download instructions
        </button>
      )}

      {primaryDownloads.length > 0 ? (
        <div className="space-y-3">
          {primaryDownloads.map((link, index) => (
            <a
              key={link.url}
              href={link.url}
              onClick={() => downloaded(link)}
              className={cn(
                "no-color flex min-h-[44px] w-full items-center justify-center gap-2 rounded-lg font-semibold transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
                index === 0
                  ? "bg-primary text-primary-foreground shadow-sm hover:bg-primary/90"
                  : "border border-border text-foreground hover:bg-foreground/5",
                compact ? "py-2.5 text-xs" : "py-3 text-sm",
              )}
            >
              Download for {link.label}
            </a>
          ))}
          {detectedOS === "mac-unknown" && (
            <p className="text-xs leading-relaxed text-muted-foreground">{WHICH_MAC}</p>
          )}

          {/* ONE path leads: the download for this machine. Every other way
              to install — the other builds and, on a Mac, the Homebrew cask —
              sits behind this one disclosure, so the screen never shows two
              install instructions at once. */}
          <button
            type="button"
            onClick={() => setShowOtherPlatforms(!showOtherPlatforms)}
            aria-expanded={showOtherPlatforms}
            className="min-h-[44px] w-full text-center text-xs text-muted-foreground transition-colors hover:text-foreground"
          >
            {showOtherPlatforms
              ? "Hide"
              : supportsHomebrewCask(detectedOS)
                ? "Other downloads or Homebrew"
                : "Other downloads"}
          </button>

          {showOtherPlatforms && (
            <div className="space-y-3">
              <div className="space-y-1.5">
                {otherDownloads.map((link) => (
                  <a
                    key={link.url}
                    href={link.url}
                    onClick={() => downloaded(link)}
                    className="no-color flex min-h-[44px] items-center justify-between rounded px-3 py-2 text-xs text-muted-foreground transition-colors hover:bg-muted/50 hover:text-foreground"
                  >
                    <span>{link.label}</span>
                    <span className="text-primary-ink">Download</span>
                  </a>
                ))}
              </div>
              {supportsHomebrewCask(detectedOS) && (
                <div className="space-y-1.5">
                  <span className="block text-xs text-muted-foreground">Or use Homebrew</span>
                  <CommandBlock command={HOMEBREW_CASK_INSTALL} label="Homebrew install command" />
                </div>
              )}
            </div>
          )}
        </div>
      ) : (
        // Unknown platform: show every build rather than guessing wrong.
        <div className="space-y-1.5">
          <p className="text-xs leading-relaxed text-muted-foreground">
            Pick the one for the computer you want to connect: Mac, Windows or
            Linux. {WHICH_MAC}
          </p>
          {DOWNLOAD_LINKS.map((link) => (
            <a
              key={link.url}
              href={link.url}
              onClick={() => downloaded(link)}
              className="no-color flex min-h-[44px] items-center justify-between rounded border border-border/40 px-3 py-2 text-xs text-foreground transition-colors hover:bg-muted/50"
            >
              <span>{link.label}</span>
              <span className="text-primary-ink">Download</span>
            </a>
          ))}
        </div>
      )}

      {!hideHelp && <SetupHelp label="Download help">
        <p>The installer includes the Reliant CLI and adds it to your PATH when you first open the app. No separate CLI download is needed.</p>
        {collapsedNote && <p>{collapsedNote}</p>}
      </SetupHelp>}

      {/* Homebrew casks are macOS-only. Rendering this unconditionally sent
          Windows and Linux users to a command that cannot work, on the one
          screen meant to unblock them. On a Mac it lives in the "Other
          downloads" disclosure above; on an unknown platform,
          where there is no primary download, it is offered as a labelled
          alternative rather than as *the* answer. */}
      {detectedOS === "unknown" ? (
        <div className="space-y-1.5">
          <span className="block text-xs text-muted-foreground">macOS alternative · Homebrew</span>
          <CommandBlock
            command={HOMEBREW_CASK_INSTALL}
            label="Homebrew install command"
          />
        </div>
      ) : null}
    </div>
  );
}
