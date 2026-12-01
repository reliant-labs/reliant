/** The Forge demo has no signed-in account and cannot change its owner. */
import type {
  currentSessionOwner as readSessionOwner,
  isCurrentSessionOwner as checkSessionOwner,
} from "./sessionOwner";

const anonymousOwner = Object.freeze({ userId: null, epoch: 0 });

// Shared route code can read the epoch. Missing auth and credential exports
// are intentional: the demo must not gain a production auth dependency.
export const currentSessionOwner: typeof readSessionOwner = () => anonymousOwner;

// Anonymous demo work is never owned by an authenticated session. Keep the
// shared attachment path fail-closed without importing production auth.
export const isCurrentSessionOwner: typeof checkSessionOwner = () => false;
