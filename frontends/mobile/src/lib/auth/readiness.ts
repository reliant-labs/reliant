// The production control plane is the only recipient of this credential.
// GetCurrentUser is Connect unary JSON; false proto3 booleans may be omitted.
const CURRENT_USER = "https://admin.reliantapi.com/controlplane.v1.UserService/GetCurrentUser";
export const SETUP_URL = "https://app.reliantlabs.io/";

export type Readiness = "ready" | "incomplete" | "unavailable" | "invalid";

export async function checkReadiness(token: string, fetchImpl: (url: string, init: RequestInit) => Promise<Response>): Promise<Readiness> {
  const controller = new AbortController();
  const timeout = setTimeout(() => controller.abort(), 10_000);
  try {
    const response = await fetchImpl(CURRENT_USER, {
      method: "POST",
      headers: { "Content-Type": "application/json", "Connect-Protocol-Version": "1", Authorization: `Bearer ${token}` },
      body: "{}",
      credentials: "omit",
      redirect: "error",
      signal: controller.signal,
    });
    if (response.redirected) return "unavailable";
    if (response.status === 401) return "invalid";
    if (!response.ok) return "unavailable";
    const body: unknown = await response.json();
    if (!body || typeof body !== "object" || Array.isArray(body) || !("user" in body)) return "unavailable";
    const user = body.user;
    if (!user || typeof user !== "object" || Array.isArray(user)) return "unavailable";
    const completed = "onboardingCompleted" in user ? user.onboardingCompleted : false;
    if (typeof completed !== "boolean") return "unavailable";
    return completed ? "ready" : "incomplete";
  } catch {
    return "unavailable";
  } finally {
    clearTimeout(timeout);
  }
}
