import type { MachineFilter } from "./machine-filter";

/** Validate the same representation used by the web's existing Zustand state. */
export function decodeMachineFilter(value: unknown): string[] | null {
  return Array.isArray(value) &&
    value.every((id) => typeof id === "string" && id.length > 0)
    ? [...value]
    : null;
}

export function parseMachineFilter(raw: string | null): string[] | null {
  if (raw === null) return null;
  try {
    return decodeMachineFilter(JSON.parse(raw));
  } catch {
    return null;
  }
}

export function serializeMachineFilter(value: MachineFilter): string {
  return JSON.stringify(decodeMachineFilter(value));
}

/** Unambiguous durable scope; platform adapters encode it for their storage. */
export function machineFilterPreferenceScope(
  origin: string,
  subject: string,
  orgId: string,
): string {
  return JSON.stringify([origin, subject, orgId]);
}
