/**
 * "Add to Home Screen" in the phone drawer's footer: a nav row like the ones
 * above it, gone once Reliant runs from the home screen.
 *
 * It opens the browser's own install dialog where there is one (Chrome on
 * Android), else a sheet with the steps for this phone. The steps are a layer
 * over the drawer, never rows inside it: the footer does not scroll, so
 * anything that grows there takes its height from the nav above.
 */

import { useState } from "react";
import { EllipsisVertical, Share, Smartphone, SquareCheck, SquarePlus, type LucideIcon } from "lucide-react";
import { dialogOpener } from "../../lib/dialogOpener";
import { openInstallPrompt, useOnHomeScreen } from "../../lib/homeScreenInstall";
import { SheetCloseButton } from "../Chat/ComposerSheet";
import Modal from "../forge-ui/modal";
import { SidebarRow } from "../Layout/sidebar/primitives";

type Platform = "ios" | "android";

interface Guide {
  steps: { icon: LucideIcon; label: string; hint: string }[];
  /** What to try when the menu has no such option. */
  missing: string;
  /** The link to the other platform's steps. */
  other: string;
}

const GUIDES: Record<Platform, Guide> = {
  ios: {
    steps: [
      { icon: Share, label: "Tap Share", hint: "In Safari's toolbar, or inside its ••• menu." },
      { icon: SquarePlus, label: "Choose Add to Home Screen", hint: "Scroll down the list if you don't see it." },
      { icon: SquareCheck, label: "Tap Add", hint: "Leave Open as Web App on if it's offered." },
    ],
    missing: "Option missing? Open Reliant in Safari, not inside another app.",
    other: "Show steps for Android",
  },
  android: {
    steps: [
      { icon: EllipsisVertical, label: "Open Chrome's menu", hint: "The three dots beside the address bar." },
      { icon: SquarePlus, label: "Choose Add to Home screen", hint: "It may be called Install app." },
      { icon: SquareCheck, label: "Tap Install", hint: "Create shortcut works too, but may open in a browser tab." },
    ],
    missing: "Option missing? Open Reliant in Chrome, not inside another app.",
    other: "Show steps for iPhone and iPad",
  },
};

// An iPad reports itself as a Mac, so everything but Android starts on the iOS steps.
const thisPlatform = (): Platform => (/Android/i.test(navigator.userAgent) ? "android" : "ios");

export function MobileInstallMenuItem() {
  const onHomeScreen = useOnHomeScreen();
  const [sheet, setSheet] = useState<{ opener: HTMLElement | null } | null>(null);

  if (onHomeScreen) return null;

  const install = async () => {
    // Capture before awaiting: Safari does not focus a tapped button.
    const opener = dialogOpener();
    if (!(await openInstallPrompt())) {
      // Modal restores the focused control, even when another drawer row had focus.
      opener?.focus({ preventScroll: true });
      setSheet({ opener });
    }
  };

  return (
    <>
      <SidebarRow
        icon={<Smartphone className="size-4" />}
        label="Add to Home Screen"
        onClick={() => void install()}
        testId="mobile-nav-install"
      />
      {sheet && <InstallSheet opener={sheet.opener} onClose={() => setSheet(null)} />}
    </>
  );
}

/** The steps, for this phone first. Also opened where push notifications need the home screen (Push/PushDevices). */
export function InstallSheet({ opener, onClose }: { opener: HTMLElement | null; onClose: () => void }) {
  const [platform, setPlatform] = useState(thisPlatform);
  const guide = GUIDES[platform];

  return (
    <Modal
      open
      title="Add to Home Screen"
      description="Opens full screen, like an app."
      onClose={onClose}
      fallbackFocus={() => opener?.focus()}
      size="sm"
      // On a phone the card sits at the bottom, by the thumb.
      overlayClassName="max-sm:items-end"
      hideCloseButton
      headerActions={<SheetCloseButton onClose={onClose} />}
    >
      {/* Focusable, so the Modal's first focus is here: on the link below, it would scroll step 1 away on a short screen. */}
      <ol
        role="list"
        tabIndex={0}
        aria-label={platform === "ios" ? "Steps for iPhone and iPad" : "Steps for Android"}
        className="space-y-4 rounded-md focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
      >
        {guide.steps.map(({ icon: Icon, label, hint }) => (
          <li key={label} className="flex items-center gap-3">
            <span
              aria-hidden="true"
              className="flex size-10 shrink-0 items-center justify-center rounded-md border border-border/60 bg-background text-foreground"
            >
              <Icon className="size-5" />
            </span>
            <span className="min-w-0">
              <span className="block text-ui font-medium text-foreground">{label}</span>
              <span className="block text-meta text-muted-foreground">{hint}</span>
            </span>
          </li>
        ))}
      </ol>
      <p className="mt-5 text-meta text-muted-foreground">{guide.missing} Reliant still needs an internet connection.</p>
      <button
        type="button"
        onClick={() => setPlatform(platform === "ios" ? "android" : "ios")}
        className="mt-1 flex min-h-[44px] items-center rounded-md text-ui font-medium text-primary-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
      >
        {guide.other}
      </button>
    </Modal>
  );
}
