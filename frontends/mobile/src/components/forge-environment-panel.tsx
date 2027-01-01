import { useEffect, useRef, useState, type ReactNode } from "react";
import { Pressable, Text, View } from "react-native";
import { getIdentityEpoch } from "../lib/auth/session-token";
import { ControlPlaneReadError, type EnvironmentScope } from "../lib/control-plane-read";
import { listForgeApps, listForgeEnvironments } from "../lib/forge-roster";
import { listMyOrganizations } from "../lib/organizations";
import { usePalette } from "../lib/theme";
import { Action } from "./action";

/** One selection's revalidation is shared only while it is in flight. */
export function createEnvironmentVerifier(scope: EnvironmentScope, retire: () => void) {
  const controller = new AbortController();
  const epoch = getIdentityEpoch();
  let pending: Promise<void> | undefined;
  const current = () => !controller.signal.aborted && epoch === getIdentityEpoch();
  return {
    signal: controller.signal,
    stop: () => controller.abort(),
    verify: () => {
      if (!current()) return Promise.reject(new Error("Retired selection"));
      if (!pending) {
        const check = (async () => {
          const memberships = await listMyOrganizations(controller.signal);
          if (!current()) throw new Error("Retired selection");
          if (!memberships.organizations.some((org) => org.id === scope.orgId)) {
            retire();
            throw new Error("Retired selection");
          }
          const roster = await listForgeApps(memberships, scope.orgId, controller.signal);
          if (!current()) throw new Error("Retired selection");
          if (!roster.apps.includes(scope.project)) {
            retire();
            throw new Error("Retired selection");
          }
          const environments = await listForgeEnvironments(
            roster,
            scope.project,
            controller.signal,
          );
          if (!current()) throw new Error("Retired selection");
          if (!environments.some((env) => env.id === scope.environmentId)) {
            retire();
            throw new Error("Retired selection");
          }
        })();
        pending = check.finally(() => {
          pending = undefined;
        });
      }
      return pending;
    },
  };
}

type Verifier = ReturnType<typeof createEnvironmentVerifier>;
type Status<T> =
  | { kind: "loading" }
  | { kind: "ready"; value: T }
  | { kind: "denied" | "unavailable" };

/** Passive typed decoder and renderer; the host owns all lifecycle and errors. */
export function ForgeEnvironmentPanel<T>({
  label,
  verify,
  signal,
  read,
  decode,
  render,
}: {
  label: string;
  verify: Verifier["verify"];
  signal: AbortSignal;
  read: (signal: AbortSignal) => Promise<unknown>;
  decode: (body: unknown) => T;
  render: (value: T) => ReactNode;
}) {
  const c = usePalette();
  const [open, setOpen] = useState(false);
  const [status, setStatus] = useState<Status<T>>();
  const intent = useRef(0);
  const active = useRef<AbortController | undefined>(undefined);
  useEffect(() => {
    const abort = () => {
      intent.current++;
      active.current?.abort();
    };
    signal.addEventListener("abort", abort);
    return () => {
      signal.removeEventListener("abort", abort);
      abort();
    };
  }, [signal]);
  const stop = () => {
    intent.current++;
    active.current?.abort();
    active.current = undefined;
  };
  const load = () => {
    stop();
    const token = intent.current;
    const epoch = getIdentityEpoch();
    const controller = new AbortController();
    active.current = controller;
    setStatus({ kind: "loading" });
    const current = () =>
      !signal.aborted &&
      !controller.signal.aborted &&
      intent.current === token &&
      epoch === getIdentityEpoch();
    void (async () => {
      try {
        await verify();
        if (!current()) return;
        const body = await read(controller.signal);
        if (!current()) return;
        const value = decode(body);
        if (current()) setStatus({ kind: "ready", value });
      } catch (error) {
        if (current())
          setStatus({
            kind:
              error instanceof ControlPlaneReadError && error.kind === "denied"
                ? "denied"
                : "unavailable",
          });
      }
    })();
  };
  return (
    <View>
      <Pressable
        accessibilityRole="button"
        accessibilityLabel={label}
        accessibilityState={{ expanded: open }}
        onPress={() => {
          if (open) {
            stop();
            setStatus(undefined);
            setOpen(false);
          } else {
            setOpen(true);
            load();
          }
        }}
      >
        <Text style={{ color: c.ink }}>
          {label} {open ? "−" : "+"}
        </Text>
      </Pressable>
      {open && status?.kind === "loading" ? (
        <Text style={{ color: c.quiet }}>Loading {label}…</Text>
      ) : null}
      {open && status?.kind === "denied" ? (
        <Text accessibilityRole="alert" style={{ color: c.ink }}>
          Access denied for {label}.
        </Text>
      ) : null}
      {open && status?.kind === "unavailable" ? (
        <Text accessibilityRole="alert" style={{ color: c.ink }}>
          {label} unavailable. Try again.
        </Text>
      ) : null}
      {open && status?.kind === "ready" ? render(status.value) : null}
      {open ? <Action label={`Refresh ${label}`} colors={c} onPress={load} /> : null}
    </View>
  );
}
