// Copyright (c) 2026 Reliant Labs

/**
 * Signing out ends this browser's push notifications: on the server first,
 * while the credential that may do it still works.
 */

import { beforeEach, describe, expect, it, vi } from "vitest";

const order = vi.hoisted(() => [] as string[]);
const reset = { getState: () => ({ reset: vi.fn() }) };

vi.mock("../chatStore", () => ({ useChatStore: reset }));
vi.mock("../projectStore", () => ({ useProjectStore: reset }));
vi.mock("../worktreeStore", () => ({ useWorktreeStore: reset }));
vi.mock("../chatNavigationStore", () => ({ useChatNavigationStore: reset }));
vi.mock("../attachmentStore", () => ({ useAttachmentStore: reset }));
vi.mock("@/lib/supabase", () => ({
  supabase: {
    auth: {
      signOut: vi.fn(async () => {
        order.push("credential dropped");
        return { error: null };
      }),
    },
  },
}));

import { create } from "@bufbuild/protobuf";
import { RemovePushDeviceResponseSchema } from "@/gen/reliant/v1/push_pb";
import { setTransport } from "@/lib/connect";
import { readPushRecord, writePushRecord } from "@/lib/pushDevice";
import { mockTransport } from "@/lib/test-utils";
import { useAuthStore } from "../authStore";

beforeEach(() => {
  order.length = 0;
  localStorage.setItem("reliant-api-key", "key");
  writePushRecord({ userId: "u-1", deviceId: "d-1" });
});

describe("signOut in a browser that gets push notifications", () => {
  it("removes the device before the credential is dropped", async () => {
    setTransport(
      mockTransport({
        "PushService.RemovePushDevice": (req: unknown) => {
          order.push(`removed ${(req as { deviceId: string }).deviceId} with ${localStorage.getItem("reliant-api-key")}`);
          return create(RemovePushDeviceResponseSchema, {});
        },
      }),
    );
    await useAuthStore.getState().signOut();
    expect(order).toEqual(["removed d-1 with key", "credential dropped"]);
    expect(readPushRecord()).toBeNull();
  });

  it("signs out all the same when the server cannot be told", async () => {
    setTransport(mockTransport({ "PushService.RemovePushDevice": { error: new Error("down") } }));
    await useAuthStore.getState().signOut();
    expect(order).toEqual(["credential dropped"]);
    expect(readPushRecord()).toBeNull();
  });
});
