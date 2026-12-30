/**
 * What to call a machine, everywhere a machine is named.
 *
 * A machine has two candidate labels and they mean different things:
 *
 * - `name` is what its owner called it. The control plane owns it and mirrors
 *   it into the registry.
 * - `hostname` is where it runs. That can name a self-hosted computer but is
 *   an infrastructure identifier for a managed machine.
 *
 * Prefer the chosen name, then a real self-hosted hostname, then a short
 * ID-derived label. Never present a managed hostname as a machine name.
 */
export interface NameableMachine {
  daemonId: string;
  name?: string;
  hostname?: string;
  daemonType?: string;
}

const UUID_RE = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;

export function isManagedMachine(d: Pick<NameableMachine, "daemonType">): boolean {
  return d.daemonType === "managed";
}

function isPlaceholderLabel(label: string, daemonId: string): boolean {
  return !label || label.toLowerCase() === (daemonId || "").toLowerCase() || UUID_RE.test(label);
}

export function machineDisplayName(d: NameableMachine): string {
  const name = d.name?.trim() ?? "";
  if (!isPlaceholderLabel(name, d.daemonId)) return name;

  const id = (d.daemonId || "").slice(0, 8);
  if (isManagedMachine(d)) {
    return id ? `Sandbox (${id})` : "Sandbox";
  }
  const hostname = d.hostname?.trim() ?? "";
  if (!isPlaceholderLabel(hostname, d.daemonId)) return hostname;
  return id ? `Self-hosted machine (${id})` : "Self-hosted machine";
}

/** Use the caller's copy when the registry row hasn't loaded. */
export function machineDisplayNameOr(
  d: NameableMachine | null | undefined,
  fallback: string,
): string {
  return d ? machineDisplayName(d) : fallback;
}
