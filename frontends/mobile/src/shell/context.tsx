import type { TopLevelDestination } from "@reliantlabs/app-core/navigation";
import {
  createContext,
  useContext,
  useEffect,
  useLayoutEffect,
  useRef,
  useSyncExternalStore,
} from "react";
import { getIdentityEpoch, onSessionTokenChange } from "../lib/auth/session-token";
import type { Organization } from "../lib/organizations";

/** What the other tabs know about the session Agents owns. */
export type ShellSession = {
  status: "loading" | "unavailable" | "choose" | "ready";
  readOnly: boolean;
  email?: string;
  orgId?: string;
  organizations: Organization[];
  /** Set only for a session that may read this organization's console. */
  organization?: Organization;
  selectOrg: (id: string) => void;
  retry: () => void;
  logout: () => void;
  /** The sign-in this was resolved under; another one must resolve its own. */
  identityEpoch: number;
};

export type Shell = {
  selected: TopLevelDestination;
  /** False while another tab is showing: Agents must not poll then. */
  agentsVisible: boolean;
  /** Width the app's own trailing rail takes from screen content (iOS). */
  trailingInset: number;
  /** Width of the rail beside the tabs, outside screen content (Android). */
  leadingInset: number;
  session: ShellSession | null;
  publish: (session: ShellSession | null) => void;
  revealAgents: () => void;
};

export const ShellContext = createContext<Shell | null>(null);

/** Null outside the tab shell, as for a component rendered on its own. */
export const useShell = () => useContext(ShellContext);

/** A React Query refetch interval that stops while Agents is hidden. */
export function usePollInterval(ms: number): number | false {
  return useShell()?.agentsVisible === false ? false : ms;
}

/**
 * Hands Agents' organization choice to the other tabs, so there is one
 * selection and one membership check however many tabs show it.
 */
export function usePublishShellSession(session: Omit<ShellSession, "identityEpoch">) {
  const publish = useShell()?.publish;
  const identityEpoch = useSyncExternalStore(
    onSessionTokenChange,
    getIdentityEpoch,
    getIdentityEpoch,
  );
  const latest = useRef(session);
  useLayoutEffect(() => {
    latest.current = session;
  });
  const changed = JSON.stringify([
    identityEpoch,
    session.status,
    session.readOnly,
    session.email,
    session.orgId,
    session.organization?.id,
    session.organizations.map((org) => [org.id, org.name]),
  ]);
  useEffect(() => {
    publish?.({
      ...latest.current,
      identityEpoch,
      selectOrg: (id) => latest.current.selectOrg(id),
      retry: () => latest.current.retry(),
      logout: () => latest.current.logout(),
    });
  }, [publish, changed, identityEpoch]);
  useEffect(() => () => publish?.(null), [publish]);
}
