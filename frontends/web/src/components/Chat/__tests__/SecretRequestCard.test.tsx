// Copyright (c) 2025 Reliant Labs

import { beforeEach, describe, expect, it, vi } from "vitest";
<<<<<<< HEAD
import { fireEvent, render, screen, waitFor } from "@testing-library/react";
=======
import { render, screen, waitFor } from "@testing-library/react";
>>>>>>> refs/remotes/origin/main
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
<<<<<<< HEAD

  it("sends a provide value on approve and clears it from the card", async () => {
    const { container } = render(<SecretRequestCard approvalId="a1" card={card({ kind: "provide" })} />);
    const input = screen.getByLabelText(/Value for/) as HTMLInputElement;
    expect(input.type).toBe("password");
    expect(input.getAttribute("name")).toBeNull();
    expect(screen.getByText(/Reliant never stores it/)).toBeTruthy();
    fireEvent.change(input, { target: { value: "s3cr3t-value" } });
    fireEvent.click(screen.getByRole("button", { name: /^Approve/ }));
    await waitFor(() => expect(decide).toHaveBeenCalledWith("approve", { quiet: false, value: "s3cr3t-value" }));
    expect(input.value).toBe("");
    expect(container.innerHTML).not.toContain("s3cr3t-value");
  });

  it("approves a provide with no value, and never sends one on deny", async () => {
    render(<SecretRequestCard approvalId="a1" card={card({ kind: "provide" })} />);
    fireEvent.click(screen.getByRole("button", { name: /^Approve/ }));
    await waitFor(() => expect(decide).toHaveBeenCalledWith("approve", { quiet: false }));
    fireEvent.change(screen.getByLabelText(/Value for/), { target: { value: "typed" } });
    fireEvent.click(screen.getByRole("button", { name: /^Deny/ }));
    await waitFor(() => expect(decide).toHaveBeenLastCalledWith("deny", { quiet: false }));
    expect((screen.getByLabelText(/Value for/) as HTMLInputElement).value).toBe("");
  });

  it("refuses a value over 64 KiB before sending it", () => {
    render(<SecretRequestCard approvalId="a1" card={card({ kind: "provide" })} />);
    fireEvent.change(screen.getByLabelText(/Value for/), { target: { value: "é".repeat(32 * 1024 + 1) } });
    expect(screen.getByText(/larger than 64 KiB/)).toBeTruthy();
    expect((screen.getByRole("button", { name: /^Approve/ }) as HTMLButtonElement).disabled).toBe(true);
  });

  it("asks for no value on grant cards", () => {
    render(<SecretRequestCard approvalId="a1" card={card()} />);
    expect(screen.queryByLabelText(/Value for/)).toBeNull();
  });
=======
>>>>>>> refs/remotes/origin/main
});
