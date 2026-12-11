// Copyright (c) 2025 Reliant Labs

import { describe, expect, it, vi } from "vitest";
import { act, renderHook } from "@testing-library/react";
import { create } from "@bufbuild/protobuf";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import type { ReactNode } from "react";

import { SecretRequestCardSchema, SecretRequestCardStatus } from "@/gen/reliant/v1/approval_pb";

const sent: unknown[] = [];
vi.mock("@/hooks/controlplane/secret-store-service-hooks_gen", () => ({
  secretStoreServiceMutations: () => ({
    decideCredentialRequest: vi.fn(async (req: unknown) => {
      sent.push(req);
      return {};
    }),
  }),
}));
vi.mock("@/hooks/approval-queries", () => ({
  useInboxApprovalActions: () => ({ approve: vi.fn(async () => {}), deny: vi.fn(async () => {}), busy: false }),
}));
vi.mock("@/components/Forge/Secrets/useStepUpGate", () => ({
  isStepUpCancelled: () => false,
  useStepUpGate: () => ({ isOpen: false, run: <T,>(write: () => Promise<T>) => write() }),
}));

import { useSecretRequestDecision } from "../useSecretRequestDecision";

describe("useSecretRequestDecision", () => {
  it("sends a provided value to control-plane and keeps it out of React Query's caches", async () => {
    const queryClient = new QueryClient();
    const wrapper = ({ children }: { children: ReactNode }) => (
      <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
    );
    const card = create(SecretRequestCardSchema, {
      requestId: "req-1",
      environmentId: "env-1",
      secretName: "STRIPE_KEY",
      status: SecretRequestCardStatus.PENDING,
      kind: "provide",
    });
    const { result } = renderHook(() => useSecretRequestDecision(card, "ap-1"), { wrapper });

    await act(async () => {
      await expect(result.current.decide("approve", { value: "sk_live_never_cached" })).resolves.toBe(true);
    });

    expect(sent).toEqual([expect.objectContaining({ value: "sk_live_never_cached" })]);
    const cached = JSON.stringify([
      queryClient.getMutationCache().getAll().map((m) => m.state),
      queryClient.getQueryCache().getAll().map((q) => q.state.data),
    ]);
    expect(cached).not.toContain("sk_live_never_cached");
    expect(JSON.stringify(result.current)).not.toContain("sk_live_never_cached");
    expect(JSON.stringify({ ...sessionStorage })).not.toContain("sk_live_never_cached");
  });
});
