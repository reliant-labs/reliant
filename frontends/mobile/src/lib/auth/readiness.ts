import { CLOUD_ISSUER } from "./cloud";

// The production control plane is the only recipient of this credential.
// GetCurrentUser is Connect unary JSON; false proto3 booleans may be omitted.
const CURRENT_USER = `${CLOUD_ISSUER}/controlplane.v1.UserService/GetCurrentUser`;
export const SETUP_URL = "https://app.reliantlabs.io/";

export type Readiness = "ready" | "incomplete" | "unavailable" | "invalid";

export async function checkReadiness(
  token: string,
  fetchImpl: (url: string, init: RequestInit) => Promise<Response>,
): Promise<Readiness> {
  const controller = new AbortController();
  let timer: ReturnType<typeof setTimeout> | undefined;
  const timeout = new Promise<never>((_, reject) => {
    timer = setTimeout(() => {
      reject(new Error("Request timed out"));
      controller.abort();
    }, 10_000);
  });
  try {
    const request = async (): Promise<Readiness> => {
      const response = await fetchImpl(CURRENT_USER, {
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
      // A fetch implementation may resolve after the deadline despite abort.
      if (controller.signal.aborted) return "unavailable";
      if (response.redirected) return "unavailable";
      if (response.status === 401) return "invalid";
      if (!response.ok) return "unavailable";
      const body: unknown = await response.json();
      if (!body || typeof body !== "object" || Array.isArray(body) || !("user" in body))
        return "unavailable";
      const user = body.user;
      if (!user || typeof user !== "object" || Array.isArray(user)) return "unavailable";
      const completed = "onboardingCompleted" in user ? user.onboardingCompleted : false;
      if (typeof completed !== "boolean") return "unavailable";
      return completed ? "ready" : "incomplete";
    };
    return await Promise.race([request(), timeout]);
  } catch {
    return "unavailable";
  } finally {
    clearTimeout(timer);
  }
}
