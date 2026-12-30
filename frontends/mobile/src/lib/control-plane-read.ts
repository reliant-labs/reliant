import { fetch as expoFetch } from "expo/fetch";
import { CLOUD_ISSUER } from "./auth/cloud";
import { getIdentityEpoch, getSessionToken } from "./auth/session-token";
import { emitAuthExpired } from "./events";

/** A fixed-origin, person-session Connect JSON read, including body consumption. */
export async function controlPlaneRead(
  method:
    | "controlplane.v1.OrganizationService/ListMyOrganizations"
    | "controlplane.v1.DaemonService/ListDaemons",
  signal: AbortSignal,
): Promise<unknown> {
  const token = getSessionToken();
  const epoch = getIdentityEpoch();
  if (!token) throw new Error("Session unavailable");
  const controller = new AbortController();
  let interrupt!: () => void;
  const stopped = new Promise<never>((_, reject) => {
    interrupt = () => {
      controller.abort();
      reject(new Error("Control-plane lookup interrupted"));
    };
  });
  signal.addEventListener("abort", interrupt);
  const timer = setTimeout(interrupt, 10_000);
  try {
    if (signal.aborted) throw new Error("Control-plane lookup interrupted");
    return await Promise.race([
      stopped,
      (async () => {
        const response = await expoFetch(`${CLOUD_ISSUER}/${method}`, {
          method: "POST",
          headers: {
            "Content-Type": "application/json",
            "Connect-Protocol-Version": "1",
            Authorization: `Bearer ${token}`,
          },
          body: "{}",
          credentials: "omit",
          redirect: "error",
          signal: controller.signal,
        });
        if (
          response.status === 401 &&
          !controller.signal.aborted &&
          epoch === getIdentityEpoch() &&
          token === getSessionToken()
        )
          emitAuthExpired();
        if (!response.ok || response.redirected) throw new Error("Control-plane unavailable");
        const body: unknown = await response.json();
        if (controller.signal.aborted || epoch !== getIdentityEpoch())
          throw new Error("Session changed");
        return body;
      })(),
    ]);
  } finally {
    clearTimeout(timer);
    signal.removeEventListener("abort", interrupt);
  }
}

/** No org_id: the control plane returns the person's machines across all orgs. */
export async function listMachineOrganizations(
  signal: AbortSignal,
): Promise<ReadonlyMap<string, string>> {
  const body = await controlPlaneRead("controlplane.v1.DaemonService/ListDaemons", signal);
  if (!body || typeof body !== "object" || Array.isArray(body)) throw new Error("Invalid machines");
  const rows = (body as Record<string, unknown>).daemons ?? [];
  if (!Array.isArray(rows)) throw new Error("Invalid machines");
  const map = new Map<string, string>();
  for (const row of rows) {
    if (
      !row ||
      typeof row !== "object" ||
      Array.isArray(row) ||
      typeof row.id !== "string" ||
      !row.id ||
      (row.orgId !== undefined && typeof row.orgId !== "string")
    )
      throw new Error("Invalid machine");
    map.set(row.id, row.orgId ?? "");
  }
  return map;
}
