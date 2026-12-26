import { useAuthIdentity } from "@/lib/auth/use-auth";
import { loadConfig } from "@/lib/config_gen";

/**
 * Whether the desktop app is the way to connect a computer from here: it
 * includes the machine's software and connects by itself once the person signs
 * in to it (electron/src/daemon-creds.js mints the credential). Its own module
 * so onboarding's compute step can ask without importing the panel.
 *
 * No when:
 *  - this is the desktop app already (it connected the computer it runs on);
 *  - the downloadable app would not reach this deployment. A release is built
 *    for the hosted service, which is what CLI_DEFAULTS_BAKED marks
 *    (lib/cli-commands: the shipped binary's defaults match this app);
 *  - the person has no account to sign the app in with (a guest, or an API key).
 */
export function useDesktopAppPath(): boolean {
  const identity = useAuthIdentity();
  if (typeof window !== "undefined" && window.electronAPI) return false;
  if (loadConfig().CLI_DEFAULTS_BAKED !== "true") return false;
  return !identity?.isAnonymous && !identity?.isApiKey;
}
