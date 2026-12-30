import { expect, it, jest } from "@jest/globals";
import { checkReadiness } from "../src/lib/auth/readiness";

it("uses only the fixed control plane and interprets proto JSON defaults", async () => {
  const request = jest.fn<typeof fetch>().mockResolvedValue(new Response(JSON.stringify({ user: {} }), { status: 200 }));
  expect(await checkReadiness("secret", request)).toBe("incomplete");
  expect(request).toHaveBeenCalledWith("https://admin.reliantapi.com/controlplane.v1.UserService/GetCurrentUser", expect.objectContaining({ redirect: "error", headers: expect.objectContaining({ Authorization: "Bearer secret" }) }));
  request.mockResolvedValueOnce(new Response(JSON.stringify({ user: { onboardingCompleted: true } }), { status: 200 }));
  expect(await checkReadiness("secret", request)).toBe("ready");
});

it("fails closed on malformed, unavailable and invalid responses", async () => {
  const request = jest.fn<typeof fetch>();
  for (const body of [{}, { user: null }, { user: { onboardingCompleted: "true" } }]) {
    request.mockResolvedValueOnce(new Response(JSON.stringify(body), { status: 200 }));
    expect(await checkReadiness("secret", request)).toBe("unavailable");
  }
  request.mockResolvedValueOnce(new Response("", { status: 503 }));
  expect(await checkReadiness("secret", request)).toBe("unavailable");
  request.mockResolvedValueOnce(new Response("", { status: 401 }));
  expect(await checkReadiness("secret", request)).toBe("invalid");
});
