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

it("times out a stalled body and permits a retry", async () => {
  jest.useFakeTimers();
  try {
    const reading = Promise.withResolvers<void>();
    const body = Promise.withResolvers<unknown>();
    const json = jest.fn(() => {
      reading.resolve();
      return body.promise;
    });
    const request = jest.fn<typeof fetch>()
      .mockResolvedValueOnce({ ok: true, redirected: false, status: 200, json } as unknown as Response)
      .mockResolvedValueOnce(new Response(JSON.stringify({ user: { onboardingCompleted: true } }), { status: 200 }));
    const pending = checkReadiness("secret", request);
    await reading.promise;
    await jest.advanceTimersByTimeAsync(10_000);
    expect(await pending).toBe("unavailable");
    expect(request.mock.calls[0][1]?.signal?.aborted).toBe(true);
    expect(await checkReadiness("secret", request)).toBe("ready");
    expect(jest.getTimerCount()).toBe(0);
    body.reject(new Error("late body failure"));
    await Promise.resolve();
  } finally {
    jest.useRealTimers();
  }
});

it("does not decode a response that arrives after the deadline", async () => {
  jest.useFakeTimers();
  try {
    const response = Promise.withResolvers<Response>();
    const request = jest.fn<typeof fetch>().mockReturnValue(response.promise);
    const json = jest.fn();
    const pending = checkReadiness("secret", request);
    await jest.advanceTimersByTimeAsync(10_000);
    expect(await pending).toBe("unavailable");
    expect(request.mock.calls[0][1]?.signal?.aborted).toBe(true);
    response.resolve({ ok: true, redirected: false, status: 200, json } as unknown as Response);
    await Promise.resolve();
    expect(json).not.toHaveBeenCalled();
    expect(jest.getTimerCount()).toBe(0);
  } finally {
    jest.useRealTimers();
  }
});
