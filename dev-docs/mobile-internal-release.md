# Internal iOS and Android releases

Use the checked-in `mobile-internal-release` Reliant workflow. It has **no trigger**. `mode: check` is the default and does not sign or contact either store. `mode: release` requires approval for the exact platform, merged commit and build number; Android also requests approval for the stored signing and Play credentials. Use a dedicated release runner: do not use a runner that also builds untrusted pull requests or runs arbitrary agent commands.

## Provision once

| Runner | Required setup |
| --- | --- |
| Both | Attach the Reliant project to the machine. Put Node (the app's supported version), the project's pinned pnpm, Git, Bash, `curl`, Python 3, and `shasum` on the **daemon's** PATH (not only in interactive shell startup). Permit access to the project, package registries and the production app's public runtime config. Use the existing `com.reliant.mobile` app ID and production backend. |
| iOS, macOS | Install Xcode/Command Line Tools and CocoaPods. Provision signing identities and matching App Store profiles in the dedicated runner account for team `23P64LQTZD`, including Sign in with Apple. Export must work noninteractively with local signing assets; the upload credential does not provision or unlock them. The runner operator provisions an authorized App Store Connect **team API key** where only this runner account can read it, and configures `APPLE_API_KEYS_DIR` (absolute directory containing `AuthKey_<key-id>.p8`), `APPLE_API_KEY_ID`, `APPLE_API_ISSUER_ID`, and `APPLE_APP_ID` (numeric App Store Connect app ID) in the runner environment. No private key bytes in YAML, Git, chat, or runner logs. The script passes that explicit directory to Apple's tool; it does not use a human's Xcode account. |
| Android, Linux | Install a compatible JDK, the Android SDK packages required by Expo, `bundletool`, and a tested version of Fastlane on the daemon's PATH. Set `ANDROID_HOME` on the runner. Use a signed-in Reliant daemon with Linux credential containment enabled. The Play app must already be set up for `com.reliant.mobile`, with Play App Signing configured, the upload key registered, and the service account allowed to release to internal testing. Do any required initial/draft submission and account onboarding in Play Console first; this workflow does not create or bootstrap the app. |

For Android, an administrator stores these five values in the approved Reliant/Forge environment `reliant/mobile-release`: `ANDROID_UPLOAD_KEYSTORE_BASE64`, `ANDROID_UPLOAD_STORE_PASSWORD`, `ANDROID_UPLOAD_KEY_ALIAS`, `ANDROID_UPLOAD_KEY_PASSWORD`, and `GOOGLE_PLAY_SERVICE_ACCOUNT_JSON`. Do not put them into workflow inputs or paste them into chat. The Linux run uses `reliant secret exec`; review its command and secret-use card before approving. That CLI refuses on macOS, which is why the Mac uses its operator-provisioned key directory instead. When testing setup, prefer `check` first and do not use store credentials to diagnose dependencies.

## Run from merged main

1. Get the full SHA of `refs/heads/main` in `reliant-labs/reliant`. The workflow clones a fresh shallow copy on the selected runner and refuses if that branch no longer matches the requested SHA. It never builds from the chat's checkout, a PR head, or uncommitted changes.
2. Check **App Store Connect → TestFlight** or **Play Console → App bundle explorer** and choose an unused, increasing build number for that platform. The stores are the authority; this workflow does not allocate numbers. The runner reserves each number locally to avoid accidental replay, including ambiguous failures. Coordinate numbers if multiple runners can release to the same app.
3. In Reliant, run **Mobile internal release** on the dedicated runner with `platform`, `mode`, `commit` and `build_number`. Use `mode: check` to start. Once the setup is verified, explicitly select `release` and approve the card. The workflow performs a frozen install, targeted mobile Jest tests and TypeScript before the platform build.
4. After a successful command, verify the actual store build and tester availability in **TestFlight** or **Play Console**. Check the version, build number, internal track/group and store processing status. An accepted upload is not proof it has processed or reached testers. This workflow does not assign TestFlight groups or publish an App Store release.

The runner preserves the signed IPA/AAB, source SHA, app version, artifact digest, and attempt/acceptance markers under `~/.reliant-mobile-releases/<platform>/<build_number>/`. Keep this directory private. A failed or interrupted upload can still have reached the store. Check its server-side status before choosing a new number; don't remove the local reservation just to force a retry. This workflow never overwrites a prior artifact, widens a track, or promotes a public release.

## Contain and recover a bad internal build

The release operator who approved the run owns the store checks and recovery, with an App Store Connect or Play Console administrator if their permissions are insufficient. If processing fails, the wrong build appears, or testers report a broken build, stop further release attempts and notify internal testers not to install or use that build. Store controls stop future distribution; they cannot uninstall copies already on devices.

- **iOS:** In **App Store Connect → TestFlight**, select the exact version/build and use **Expire Build** to stop testing it. Remove it from internal testing groups as needed and verify it is no longer available to those testers. If processing is still pending, reconcile its eventual status and expire it when the console permits. Do not assume an upload failure means the build is absent.
- **Android:** In **Play Console → Testing → Internal testing**, inspect the exact release/versionCode. Discard it if it is still a draft; if already active, halt the release or remove/deactivate it from internal testing where the console supports that state. Verify the resulting track contents and tester access. If the active completed release cannot be withdrawn in that state, notify testers and prioritize a corrected higher-versionCode internal release; do not claim that distribution has stopped merely because an attempt was halted.

Preserve the runner's reservation, signed artifact, digest, source SHA and attempt/acceptance markers. Record the store's build status and the containment action alongside the release evidence; reconcile any ambiguous upload before proceeding. Never delete a reservation to retry, replace an accepted artifact, or reuse its build number. For replacement, choose a new increasing platform build number, run the checks on the corrected merged commit and obtain release approval again. Do not promote either build to a public track as a recovery shortcut.

After replacement, the release operator repeats the live verification: confirm signing/store acceptance and completed processing, the exact version/build and intended internal track or TestFlight group, then have an internal tester install and launch it and verify production sign-in and a conversation. Confirm the bad build is unavailable where withdrawal is supported and tell testers which corrected build to install. Record the outcome; an accepted upload alone is not recovery.

## Forge's role

The upload commands use the same tool and internal Play flags as Forge's `testflight.Upload` and `googleplay.Upload` presets. The workflow uses selected flags directly for now: Apple also needs this project's explicit `testFlightInternalTestingOnly` export, and Linux consumes two different credential types (APK signing and Play upload) through approved execution. No Forge backend environment is deployed by this workflow. Adopting the full `forge.ShellBuild`/`forge.BuildOutput` release ledger is a separate step once both artifact paths are verified on their release runners. Public release should be a separate approval and use a production-eligible tested build, not the iOS internal-only IPA.

## Validate changes without a store

```sh
reliant workflow validate .reliant/workflows/mobile-internal-release.yaml
reliant workflow scenario run .reliant/workflows/mobile-internal-release.yaml
bash scripts/mobile-release/test-ios.sh
bash scripts/mobile-release/test-android.sh
bash scripts/mobile-release/test-run.sh
```

The scenarios exercise the actual workflow control flow with mocked activities. The shell tests use fake platform tools. They do not verify real signing, a Play account, or delivery to testers.
