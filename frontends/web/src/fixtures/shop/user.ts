// Copyright (c) 2026 Reliant Labs

/**
 * The shop story's signed-in person, Alex Demo (workspace.ts re-exports it):
 * the pack's GetCurrentUser and the screenshot harness's user, so the nav's
 * account row and the pack agree.
 *
 * A module of its own, with no imports, so a reader of it never carries the
 * pack's reliant protos with it.
 */
export const APP_USER = { id: "00000000-0000-4000-8000-00000000a1ec", email: "alex@example.com", name: "Alex Demo" } as const;
