// Copyright (c) 2026 Reliant Labs
import { afterEach, beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";

import {
  deviceLabel,
  pushSupport,
  readPushRecord,
  registrationRequest,
  releaseDeviceOfOthers,
  releaseThisDevice,
  resumePushRelease,
  signOutThisDevice,
  subscribeThisBrowser,
  writePushRecord,
} from "../pushDevice";

const IPHONE = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Mobile/15E148 Safari/604.1";
const MAC_SAFARI = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Safari/605.1.15";
const ANDROID = "Mozilla/5.0 (Linux; Android 10; K) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Mobile Safari/537.36";
const EDGE = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/140.0.0.0 Safari/537.36 Edg/140.0.0.0";

// base64url of the bytes 1, 2, 251, 255.
const KEY = "AQL7_w";
const KEY_BYTES = [1, 2, 251, 255];

function subscription() {
  return {
    endpoint: "https://push.example/1",
    getKey: (name: string) => new Uint8Array(name === "auth" ? [250] : [4, 5]).buffer,
    unsubscribe: vi.fn(async () => true),
  };
}

let current: ReturnType<typeof subscription> | null;
const fresh = subscription();
const pushManager = { getSubscription: vi.fn(async () => current), subscribe: vi.fn(async (_: PushSubscriptionOptionsInit) => fresh) };
const registration = { active: { state: "activated" }, pushManager, unregister: vi.fn(async () => true) };
const register = vi.fn(async () => registration);
const requestPermission = vi.fn(async () => "granted");

function browser(userAgent: string, extra: Record<string, unknown> = {}) {
  vi.stubGlobal("navigator", {
    userAgent,
    maxTouchPoints: 0,
    serviceWorker: { register, getRegistration: vi.fn(async () => registration) },
    ...extra,
  });
}

beforeEach(() => {
  vi.clearAllMocks();
  current = null;
  registration.unregister.mockImplementation(async () => true);
  localStorage.clear();
  vi.stubGlobal("PushManager", class {});
  vi.stubGlobal("Notification", { requestPermission, permission: "default" });
  browser(ANDROID);
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  delete (window as { electronAPI?: unknown }).electronAPI;
});

describe("what this browser is", () => {
  it("needs the Home Screen on iOS, an iPad that says it is a Mac included", () => {
    browser(IPHONE);
    expect(pushSupport()).toBe("install");
    browser(MAC_SAFARI, { maxTouchPoints: 5 });
    expect(pushSupport()).toBe("install");
    expect(deviceLabel()).toBe("Safari on iPad");
    browser(IPHONE, { standalone: true });
    expect(pushSupport()).toBe("yes");
    expect(deviceLabel()).toBe("Reliant on iPhone");
  });

  it("tells the others apart", () => {
    expect(pushSupport()).toBe("yes");
    expect(deviceLabel()).toBe("Chrome on Android");
    browser(MAC_SAFARI);
    expect(deviceLabel()).toBe("Safari on Mac");
    browser(EDGE);
    expect(deviceLabel()).toBe("Edge on Windows");
    vi.stubGlobal("navigator", { userAgent: ANDROID, maxTouchPoints: 0 });
    expect(pushSupport()).toBe("no");
    (window as { electronAPI?: unknown }).electronAPI = {};
    expect(pushSupport()).toBe("desktop");
  });
});

describe("subscribeThisBrowser", () => {
  it("asks for permission before anything else, and stops at a no", async () => {
    requestPermission.mockResolvedValueOnce("denied");
    const pending = subscribeThisBrowser(KEY);
    // In the same tick as the click: a browser shows the question only then.
    expect(requestPermission).toHaveBeenCalled();
    expect(await pending).toBeNull();
    expect(register).not.toHaveBeenCalled();
  });

  it("registers the worker for a scope with no page in it, and subscribes with the server's key", async () => {
    expect(await subscribeThisBrowser(KEY)).toBe(fresh);
    expect(register).toHaveBeenCalledWith("/push-notifications/sw.js", { scope: "/push-notifications/", updateViaCache: "none" });
    const options = pushManager.subscribe.mock.calls[0][0];
    expect(options.userVisibleOnly).toBe(true);
    expect([...(options.applicationServerKey as Uint8Array)]).toEqual(KEY_BYTES);
  });

  it("replaces a subscription that is there already", async () => {
    current = subscription();
    expect(await subscribeThisBrowser(KEY)).toBe(fresh);
    expect(current.unsubscribe).toHaveBeenCalled();
  });

  it("tells the server the address and keys, base64url", () => {
    const request = registrationRequest(fresh as unknown as PushSubscription, KEY);
    expect(request).toMatchObject({ endpoint: "https://push.example/1", p256dh: "BAU", auth: "-g", vapidPublicKey: KEY, label: "Chrome on Android" });
  });
});

describe("letting go", () => {
  const record = { userId: "u-1", deviceId: "d-1" };

  it("ends the subscription and the worker, and never throws", async () => {
    current = subscription();
    writePushRecord(record);
    await releaseThisDevice();
    expect(current.unsubscribe).toHaveBeenCalled();
    expect(registration.unregister).toHaveBeenCalled();
    expect(readPushRecord()).toBeNull();
    current.unsubscribe.mockRejectedValueOnce(new Error("offline"));
    await expect(releaseThisDevice()).resolves.toBeUndefined();
  });

  it("at sign-out tells the server, and is not stopped by its refusal", async () => {
    current = subscription();
    writePushRecord(record);
    const remove = vi.fn().mockRejectedValue(new Error("down"));
    await signOutThisDevice(remove);
    expect(remove).toHaveBeenCalledWith("d-1", expect.anything());
    expect(current.unsubscribe).toHaveBeenCalled();
  });

  it("at sign-out waits two seconds at most", async () => {
    vi.useFakeTimers();
    writePushRecord(record);
    let signal: AbortSignal | undefined;
    const done = vi.fn();
    void signOutThisDevice((_, s) => {
      signal = s;
      return new Promise(() => {});
    }).then(done);
    await vi.advanceTimersByTimeAsync(1_999);
    expect(done).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(1);
    expect(done).toHaveBeenCalled();
    expect(signal!.aborted).toBe(true);
  });

  it("does nothing at sign-out in a browser that is not a device", async () => {
    const remove = vi.fn();
    await signOutThisDevice(remove);
    expect(remove).not.toHaveBeenCalled();
    expect(registration.unregister).not.toHaveBeenCalled();
  });

  it("offline, stays pending past the next sign-in, and is finished on reconnecting", async () => {
    const down = new Error("offline");
    current = subscription();
    current.unsubscribe.mockRejectedValue(down);
    registration.unregister.mockRejectedValue(down);
    writePushRecord(record);
    await signOutThisDevice(vi.fn().mockRejectedValue(down));
    expect(readPushRecord()).toBeNull();

    // Someone else signs in: tried again, and still not done, so they cannot turn it on.
    releaseDeviceOfOthers("u-2");
    await vi.waitFor(() => expect(current!.unsubscribe).toHaveBeenCalledTimes(2));
    await expect(subscribeThisBrowser(KEY)).rejects.toThrow("could not be removed yet");
    expect(pushManager.subscribe).not.toHaveBeenCalled();

    // A page started offline, then reconnected.
    const stop = resumePushRelease();
    await vi.waitFor(() => expect(current!.unsubscribe).toHaveBeenCalledTimes(4));
    const old = current;
    old.unsubscribe.mockImplementation(async () => {
      current = null;
      return true;
    });
    registration.unregister.mockResolvedValue(true);
    window.dispatchEvent(new Event("online"));
    await vi.waitFor(() => expect(localStorage.length).toBe(0));
    expect(old.unsubscribe).toHaveBeenCalledTimes(5);

    expect(await subscribeThisBrowser(KEY)).toBe(fresh);
    window.dispatchEvent(new Event("online"));
    expect(old.unsubscribe).toHaveBeenCalledTimes(5);
    expect(fresh.unsubscribe).not.toHaveBeenCalled();
    stop();
  });

  it("is tried once more when the browser reconnects during an attempt that then fails", async () => {
    const old = subscription();
    current = old;
    let fail!: (error: Error) => void;
    old.unsubscribe
      .mockImplementationOnce(() => new Promise((_, reject) => (fail = reject)))
      .mockImplementation(async () => {
        current = null;
        return true;
      });
    registration.unregister.mockRejectedValueOnce(new Error("offline"));
    writePushRecord(record);
    onTestFinished(resumePushRelease());
    const released = releaseThisDevice();
    await vi.waitFor(() => expect(old.unsubscribe).toHaveBeenCalledTimes(1));
    window.dispatchEvent(new Event("online"));
    fail(new Error("offline"));
    await released;
    expect(localStorage.length).toBe(0);
    expect(old.unsubscribe).toHaveBeenCalledTimes(2);
  });

  it("is tried only once more, however often the browser reconnected, and stays pending", async () => {
    const down = new Error("offline");
    current = subscription();
    let fail!: (error: Error) => void;
    current.unsubscribe.mockImplementationOnce(() => new Promise((_, reject) => (fail = reject))).mockRejectedValue(down);
    registration.unregister.mockRejectedValue(down);
    writePushRecord(record);
    onTestFinished(resumePushRelease());
    const released = releaseThisDevice();
    await vi.waitFor(() => expect(current!.unsubscribe).toHaveBeenCalledTimes(1));
    for (let i = 0; i < 3; i++) window.dispatchEvent(new Event("online"));
    fail(down);
    await released;
    expect(current.unsubscribe).toHaveBeenCalledTimes(2);
    expect(localStorage.length).toBe(1);
  });

  it("is finished by turning notifications on, when that is the first chance", async () => {
    const old = subscription();
    current = old;
    old.unsubscribe.mockRejectedValueOnce(new Error("offline")).mockImplementation(async () => {
      current = null;
      return true;
    });
    registration.unregister.mockRejectedValueOnce(new Error("offline"));
    writePushRecord(record);
    await releaseThisDevice();
    expect(await subscribeThisBrowser(KEY)).toBe(fresh);
    expect(old.unsubscribe).toHaveBeenCalledTimes(2);
  });

  it("is done once the worker was removed, though unsubscribing failed", async () => {
    current = subscription();
    current.unsubscribe.mockRejectedValue(new Error("offline"));
    writePushRecord(record);
    await signOutThisDevice(vi.fn().mockRejectedValue(new Error("down")));
    expect(localStorage.length).toBe(0);
  });

  it.each([
    ["though the server dropped the device", true],
    ["for a subscription this browser never recorded", false],
  ])("stays pending while the subscription stands, %s", async (_, recorded) => {
    current = subscription();
    current.unsubscribe.mockRejectedValueOnce(new Error("offline"));
    registration.unregister.mockRejectedValueOnce(new Error("offline"));
    if (recorded) writePushRecord(record);
    await (recorded ? signOutThisDevice(vi.fn().mockResolvedValue({})) : releaseThisDevice());
    expect(localStorage.length).toBe(1);
    releaseDeviceOfOthers("u-2");
    await vi.waitFor(() => expect(localStorage.length).toBe(0));
  });

  it.each([
    ["the same person signs back in", () => {}],
    ["the subscription ended by itself, though the worker stays", () => {
      current = null;
      registration.unregister.mockRejectedValue(new Error("offline"));
    }],
    ["the worker is gone", () => browser(ANDROID, { serviceWorker: { register, getRegistration: vi.fn(async () => undefined) } })],
  ])("does not stay stuck when %s", async (_, change) => {
    current = subscription();
    current.unsubscribe.mockRejectedValueOnce(new Error("offline"));
    registration.unregister.mockRejectedValueOnce(new Error("offline"));
    writePushRecord(record);
    await signOutThisDevice(vi.fn().mockRejectedValue(new Error("offline")));
    expect(localStorage.length).toBe(1);

    change();
    releaseDeviceOfOthers("u-1");
    await vi.waitFor(() => expect(localStorage.length).toBe(0));
    expect(await subscribeThisBrowser(KEY)).toBe(fresh);
  });

  it("releases another person's device, and keeps one's own", () => {
    writePushRecord(record);
    releaseDeviceOfOthers("u-1");
    expect(readPushRecord()).toEqual(record);
    releaseDeviceOfOthers("u-2");
    expect(readPushRecord()).toBeNull();
  });

  it("does not wait for ever for a browser that never answers, and that attempt ends nothing later", async () => {
    vi.useFakeTimers();
    const old = subscription();
    current = old;
    old.unsubscribe.mockImplementation(async () => {
      current = null;
      return true;
    });
    let answer!: (found: typeof registration) => void;
    const getRegistration = vi.fn(async () => registration).mockImplementationOnce(() => new Promise((resolve) => (answer = resolve)));
    browser(ANDROID, { serviceWorker: { register, getRegistration } });
    writePushRecord(record);
    onTestFinished(resumePushRelease());
    const signedOut = vi.fn();
    void signOutThisDevice(vi.fn().mockResolvedValue({})).then(signedOut);
    await vi.advanceTimersByTimeAsync(2_000);
    expect(signedOut).toHaveBeenCalled();
    window.dispatchEvent(new Event("online"));
    await vi.advanceTimersByTimeAsync(7_999);
    expect(getRegistration).toHaveBeenCalledTimes(1);
    expect(localStorage.length).toBe(1);
    await vi.advanceTimersByTimeAsync(1);
    expect(localStorage.length).toBe(0);
    expect(registration.unregister).toHaveBeenCalledTimes(1);

    // The next person's by now.
    current = subscription();
    answer(registration);
    await vi.advanceTimersByTimeAsync(0);
    expect(current.unsubscribe).not.toHaveBeenCalled();
    expect(registration.unregister).toHaveBeenCalledTimes(1);
  });
});
