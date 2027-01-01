// Scaffolded by forge. Yours to own — forge will not overwrite this file.
//
// Where the system browser returns after sign-in. Two forms, both allowlisted
// by the login broker from this app's forge.ClientApp:
//
//   - the private-use scheme `<app id>:/auth/handoff/callback` (the scheme in
//     app.json IS the app id), which works everywhere;
//   - a universal link / App Link, when the project declares one
//     (ClientApp.universal_link) and the OS can deliver it to the app: always
//     on Android, from iOS 17.4 (earlier iOS asks for confirmation on every
//     redirect, so it falls back to the scheme).
export const DEFAULT_REDIRECT_PATH = "/auth/handoff/callback";

export interface RedirectInputs {
  /** app.json's expo.scheme. */
  scheme: string | undefined;
  /** forge env up's explicit redirect (EXPO_PUBLIC_FORGE_HANDOFF_REDIRECT); wins when set. */
  explicit?: string;
  /** The declared universal link, if any. */
  universalLink?: string;
  os: string;
  /** Platform.Version: an Android API level, or an iOS version string. */
  osVersion: string | number;
}

function iosAtLeast(version: string | number, major: number, minor: number): boolean {
  const [a, b] = String(version).split(".");
  const have = [Number(a), Number(b ?? 0)];
  return have[0] > major || (have[0] === major && have[1] >= minor);
}

export function chooseRedirect(i: RedirectInputs): string {
  if (i.explicit) return i.explicit;
  const universal =
    i.universalLink && (i.os === "android" || (i.os === "ios" && iosAtLeast(i.osVersion, 17, 4)));
  if (universal && i.universalLink) return i.universalLink;
  if (!i.scheme) {
    throw new Error(
      "app.json declares no expo.scheme, so the browser has nowhere to return to after sign-in",
    );
  }
  return `${i.scheme}:${DEFAULT_REDIRECT_PATH}`;
}
