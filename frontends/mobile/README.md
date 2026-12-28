# Reliant Mobile

Reliant's native Agents client. This frontend uses Forge's Expo scaffold, the
same Reliant API as the web app, and the TypeScript SDK's chat session. Metro
builds the SDK client from source against this app's generated descriptors; it
does not require a web build or a separate SDK release.

## Run on an iOS simulator

From the Reliant checkout, with Xcode and CocoaPods installed:

```sh
env -u RELIANT_CONTROL_PLANE_URL task dev-up -- --device-host 127.0.0.1 -D mobile_sign_in=1
```

This starts the checkout's own local Reliant, Zitadel, web consent page and
Metro. The render option enables the Forge login broker on the dev web page
used for consent; the normal web dev default and hosted configuration are
unchanged. Use the **mobile Metro port** printed by `env up` below:

```sh
cd frontends/mobile
LANG=en_US.UTF-8 RCT_METRO_PORT=<metro-port> pnpm exec expo run:ios --no-bundler
```

If the native build still connects to port 8081, set `RCTMetroPort` on the
built simulator app's `Info.plist`, ad-hoc sign the app again, and reinstall it
with `xcrun simctl install`. Do not check in simulator builds, credentials,
or local ports. Stop only this checkout's stack with `task dev-down`.

Use a local account to sign in. Starting a project chat also needs an
available machine and a model provider for that local account. Check a
regular iPhone, iPhone Duo in both widths, and an iPad. The chat list and
conversation are separate at compact widths and side by side when both panes
fit, including when the window changes size. Verify that a selected chat stays
selected when the width changes and that the composer is reachable with the
keyboard up.

```sh
pnpm run typecheck
pnpm exec jest --runInBand
```

There is no production build or App Store submission in this dev loop.
