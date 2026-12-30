// Scaffolded by forge. Yours to own — forge will not overwrite this file.
//
// The system-browser binding for the sign-in handoff (./handoff takes it as
// `openAuthSession`, so the protocol runs in Jest without a device).
import * as WebBrowser from "expo-web-browser";

import type { AuthSessionResult } from "./handoff";

// `createTask: false` (Android only; iOS ignores it) opens the Custom Tab in
// the app's OWN task. expo-web-browser's default puts it in a separate task
// that nothing can close from JS (Android has no dismissBrowser), so a tab
// abandoned mid-sign-in (app reopened from the launcher, or killed while the
// tab was up) survives, and the NEXT sign-in brings that task back to the front
// instead of loading the new authorize URL: the person finishes a stale request
// and gets "The sign-in did not match this request" on every retry until they
// close the tab by hand. In the app's task, the redirect (MainActivity is
// singleTask) clears the tab and each sign-in opens a fresh one. Trade-off:
// reopening the app from its launcher icon mid-sign-in closes the tab and the
// sign-in reports cancelled (the recents screen keeps it open).
//
// `preferUniversalLinks` is set for an https redirect (chooseRedirect only picks
// one where the OS can deliver it): iOS 17.4+ then builds the
// ASWebAuthenticationSession with `.https(host:path:)`, which needs the app's
// associated domain; below that, or for the private-use scheme, it is ignored.
// Android has no auth session: a verified App Link is delivered to the app by
// the OS and the option does nothing there.
export function openAuthSession(url: string, redirectUri: string): Promise<AuthSessionResult> {
  return WebBrowser.openAuthSessionAsync(url, redirectUri, {
    createTask: false,
    preferUniversalLinks: redirectUri.startsWith("https://"),
  });
}
