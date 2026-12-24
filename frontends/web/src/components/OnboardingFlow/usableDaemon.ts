/**
 * Whether a person's daemons include one they can use. Two questions:
 * hasUsableDaemonForOnboarding is onboarding's (the wizard's machine step,
 * steps/ComputeStep.tsx; the returning-user heal, useReturningUserHeal.ts; the
 * checklist), and hasMachineForChats is the shell's "do chats have a
 * machine?" (onboardingGatePolicy.ts, chatSetup). Its own module so the shell
 * can import it without the wizard's step.
 */

import { DaemonStatus, type DaemonInfo } from "@/gen/reliant/v1/daemon_registry_pb";

// The "where do you want to run your daemon?" step is bootstrap-only: it
// disambiguates a brand-new user between "Reliant Cloud" and "your own
// machine." Once a daemon — local OR managed — is registered to the user's
// account, that bootstrap question is moot. The post-onboarding workspace
// picker handles selection when multiple daemons exist.
//
// "Usable" means the user has clearly already picked a daemon location, so
// the where-question must not re-appear:
//   - ACTIVE:    actively attached (the obvious case).
//   - PENDING:   a managed machine that is provisioning or cloning. The user
//                asked for it; it is coming.
//   - SUSPENDED: a real machine, deliberately parked, which resumes on use.
// DISCONNECTED / FAILED / UNSPECIFIED are skipped: a stale row, a machine
// that will never come up, or an unhealthy registration — the cases where the
// user genuinely needs to (re)decide.
//
// There used to be TWO of these predicates, one per DaemonStatus enum, because
// the UI read two different daemon lists whose numeric values collided
// (reliant ACTIVE=1 was control-plane PENDING=1; reliant IDLE=2 was
// control-plane ACTIVE=2). There is now one list and one enum, so there is one
// predicate — and PENDING and SUSPENDED are nameable here for the first time,
// which is why this reads richer than the registry half it replaces rather
// than narrower than the control-plane half. See
// docs/design/one-daemon-list.md.
export function hasUsableDaemonForOnboarding(
  daemons: ReadonlyArray<Pick<DaemonInfo, "status">>,
): boolean {
  return daemons.some(
    (d) =>
      d.status === DaemonStatus.ACTIVE ||
      d.status === DaemonStatus.PENDING ||
      d.status === DaemonStatus.SUSPENDED,
  );
}

/**
 * Whether a person's machines include one their chats can use: a different
 * question from the wizard's, so a different answer. The homes ask it
 * (onboardingGatePolicy.ts, chatSetup): an onboarded person whose machine is
 * only offline keeps their chats, and each chat says the machine is offline
 * (Chat/ComposerWakeStatus.tsx, Chat/ChatMachineNotice.tsx).
 *
 * On top of hasUsableDaemonForOnboarding:
 *   - IDLE:         attached; an older server's word for an idle ACTIVE.
 *   - DISCONNECTED, UNSPECIFIED: a machine that is not attached now (a laptop
 *                   asleep, a cloud machine whose daemon dropped), counted
 *                   only when it has registered itself (hasRegistered), so it
 *                   has worked at least once.
 * FAILED never counts, nor a row that never registered: the control plane's
 * mirror creates one for a machine before its daemon first connects, and a
 * machine that never connected is not one the person can chat on.
 */
export function hasMachineForChats(
  daemons: ReadonlyArray<Pick<DaemonInfo, "status"> & Partial<Pick<DaemonInfo, "hostname" | "platform">>>,
): boolean {
  if (hasUsableDaemonForOnboarding(daemons)) return true;
  return daemons.some(
    (d) =>
      d.status === DaemonStatus.IDLE ||
      ((d.status === DaemonStatus.DISCONNECTED || d.status === DaemonStatus.UNSPECIFIED) && hasRegistered(d)),
  );
}

/**
 * Whether the machine's daemon has registered itself, which it does each time
 * it connects: registration writes its hostname and platform
 * (store.UpsertDaemonRegistration). The control plane's mirror creates the row
 * with neither (store.UpsertDaemonIdentity), and the registry keeps no record
 * of past connections (DaemonInfo.connected_at is cleared on disconnect).
 */
export function hasRegistered(d: Partial<Pick<DaemonInfo, "hostname" | "platform">>): boolean {
  return !!(d.hostname || d.platform);
}
