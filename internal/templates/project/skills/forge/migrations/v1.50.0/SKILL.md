---
name: v1.50.0
description: Upgrade an existing Expo app to native sign-in through the login broker, and to https universal links with per-env association files.
version: v1.50.0
detection: grep -qsE '"expo"[[:space:]]*:' frontends/*/package.json && exit 0; exit 1
---

# Upgrading to v1.50.0

## Native sign-in

**Use when** the Expo app still ships the mock session. The app signs in through the
login broker's PKCE handoff in the system browser and holds an opaque bearer session in
secure storage; declare it as a `forge.ClientApp` with `sign_in = True` (sign-in is an
explicit opt-in: an app without it is telemetry-only), update the broker and add the Expo
auth files by hand. Load `forge skill load migrations/v1.50.0/native-sign-in`.

## Universal links

**Use when** an Expo app should open from an https link, or return its native sign-in
through one instead of the private scheme. Nothing changes until an app opts in. Load
`forge skill load migrations/v1.50.0/universal-links`.
