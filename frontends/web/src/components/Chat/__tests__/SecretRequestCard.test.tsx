// Copyright (c) 2025 Reliant Labs

import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import { create } from "@bufbuild/protobuf";

import { SecretRequestCardSchema, SecretRequestCardStatus } from "@/gen/reliant/v1/approval_pb";
import { recordSecretRequestIntent } from "@/lib/secretRequestIntents";

const decide = vi.fn(async (..._args: unknown[]) => true);
vi.mock("@/hooks/useSecretRequestDecision", () => ({
  useSecretRequestDecision: () => ({
    gate: { isOpen: false },
    busy: false,
    error: null,
    notice: null,
    decide,
  }),
}));
vi.mock("@/components/Forge/Secrets/StepUpDialog", () => ({ StepUpDialog: () => null }));

import { SecretRequestCard } from "../SecretRequestCard";

const card = (extra: Record<string, unknown> = {}) =>
  create(SecretRequestCardSchema, {
    requestId: "req-1",
    environmentId: "env-1",
    environment: "shop/prod",
    secretName: "CP_TOKEN",
    hosts: ["api.reliantlabs.io"],
    workflow: { displayName: "Nightly" },
    status: SecretRequestCardStatus.PENDING,
    kind: "grant",
    ...extra,
  });

describe("SecretRequestCard", () => {
  beforeEach(() => {
    sessionStorage.clear();
    decide.mockClear();
  });

  it("shows a mint's scopes and rotation", () => {
    render(<SecretRequestCard approvalId="a1" card={card({ kind: "mint", scopes: ["deploy:write", "logs:read"], ttl: "30d" })} />);
    expect(screen.getByText(/asks for a minted control-plane token in/)).toBeTruthy();
    expect(screen.getByText("Mints")).toBeTruthy();
    expect(screen.getByText("deploy:write, logs:read")).toBeTruthy();
    expect(screen.getByText(/replaced every 30d/)).toBeTruthy();
  });

  it("says a provide approval grants the current value", () => {
    render(<SecretRequestCard approvalId="a1" card={card({ kind: "provide" })} />);
    expect(screen.getByText(/asks to use the secret/)).toBeTruthy();
    expect(screen.getByText(/Approve grants the secret's current value/)).toBeTruthy();
    expect(screen.queryByText("Mints")).toBeNull();
  });

  it("approves once on its own when its tool call was approved", async () => {
    recordSecretRequestIntent("tc-1");
    const { rerender } = render(<SecretRequestCard approvalId="a1" card={card({ kind: "mint", toolCallId: "tc-1" })} />);
    await waitFor(() => expect(decide).toHaveBeenCalledWith("approve", { quiet: true }));
    rerender(<SecretRequestCard approvalId="a1" card={card({ kind: "mint", toolCallId: "tc-1", reason: "x" })} />);
    expect(decide).toHaveBeenCalledTimes(1);
  });

  it("never auto-approves provide or unmatched cards", async () => {
    recordSecretRequestIntent("tc-1");
    render(<SecretRequestCard approvalId="a1" card={card({ kind: "provide", toolCallId: "tc-1" })} />);
    render(<SecretRequestCard approvalId="a2" card={card({ requestId: "req-2", toolCallId: "tc-9" })} />);
    await new Promise((r) => setTimeout(r, 0));
    expect(decide).not.toHaveBeenCalled();
  });
});
