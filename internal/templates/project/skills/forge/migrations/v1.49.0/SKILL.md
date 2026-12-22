---
name: v1.49.0
description: Upgrade an existing Expo app to native sign-in through the login broker.
version: v1.49.0
detection: grep -qsE '"expo"[[:space:]]*:' frontends/*/package.json && exit 0; exit 1
---

# Upgrading to v1.49.0

## Native sign-in

**Use when** the Expo app still ships the mock session. The app signs in through the
login broker's PKCE handoff in the system browser and holds an opaque bearer session in
secure storage; declare it as a `forge.ClientApp` with `sign_in = True` (sign-in is an
explicit opt-in: an app without it is telemetry-only), update the broker and add the Expo
auth files by hand. Load `forge skill load migrations/v1.49.0/native-sign-in`.
