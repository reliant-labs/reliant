// Copyright (c) 2026 Reliant Labs

/**
 * The status page as a domain's target (`@status`): offered by its name only
 * for an environment whose page a domain can serve (its release declares one
 * and the control plane publishes pages: useStatusPageTargets), with what a
 * private page means for the domain, and a control plane's refusal of the
 * target read as "not available yet" rather than raw.
 */

import type { ComponentProps } from "react";
import { describe, expect, it, vi } from "vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Code, ConnectError } from "@connectrpc/connect";

import { AddDomainDialog, type DomainTargetEnv } from "../AddDomainDialog";

const PROD = (statusPage?: { public: boolean }): DomainTargetEnv => ({ name: "prod", environmentId: "env-prod", targets: [{ name: "web", kind: "static-site" }], statusPage });

function setup(overrides: Partial<ComponentProps<typeof AddDomainDialog>> = {}) {
  const onSubmit = vi.fn().mockResolvedValue(undefined);
  const view = render(<AddDomainDialog open onClose={vi.fn()} envs={[PROD()]} takenHostnames={[]} onSubmit={onSubmit} isSubmitting={false} error={null} {...overrides} />);
  return { onSubmit, ...view };
}

const options = () =>
  within(screen.getByLabelText(/^target$/i))
    .getAllByRole("option")
    .map((option) => (option as HTMLOptionElement).value);

describe("the status page as a target", () => {
  it("is not offered when the environment has no page a domain can serve (no publication, or publishing off)", () => {
    setup({ envs: [PROD(undefined)] });
    expect(options()).not.toContain("@status");
  });

  it("is offered by its name, and binds as @status", async () => {
    const user = userEvent.setup();
    const { onSubmit } = setup({ envs: [PROD({ public: true })] });
    expect(within(screen.getByLabelText(/^target$/i)).getByRole("option", { name: /Status page/ })).toHaveValue("@status");
    await user.type(screen.getByLabelText(/hostname/i), "status.example.com");
    await user.selectOptions(screen.getByLabelText(/^target$/i), "@status");
    expect(screen.getByTestId("domain-target-status-page")).toHaveTextContent("Serves prod’s public status page once the domain is live.");
    await user.click(screen.getByRole("button", { name: /add domain/i }));
    expect(onSubmit).toHaveBeenCalledWith({ hostname: "status.example.com", environmentId: "env-prod", target: "@status", redirectTo: undefined });
  });

  it("says a private page is served once public, and a live domain keeps its current site until then", async () => {
    const user = userEvent.setup();
    setup({ envs: [PROD({ public: false })] });
    await user.selectOptions(screen.getByLabelText(/^target$/i), "@status");
    const note = screen.getByTestId("domain-target-status-page");
    expect(note).toHaveTextContent("prod’s status page is private. The domain starts serving it once the page is public");
    expect(note).toHaveTextContent("a domain that is already live keeps serving its current site until then");
  });

  it("is offered even when the environment runs nothing else that serves HTTP", () => {
    setup({ envs: [{ name: "prod", environmentId: "env-prod", targets: [], statusPage: { public: true } }] });
    expect(screen.queryByTestId("domain-targets-empty")).toBeNull();
    expect(options()).toContain("@status");
  });

  it("reads a refusal of @status as not available yet, never the raw refusal", async () => {
    const user = userEvent.setup();
    const { rerender, onSubmit } = setup({ envs: [PROD({ public: true })] });
    await user.type(screen.getByLabelText(/hostname/i), "status.example.com");
    await user.selectOptions(screen.getByLabelText(/^target$/i), "@status");
    await user.click(screen.getByRole("button", { name: /add domain/i }));
    rerender(
      <AddDomainDialog
        open
        onClose={vi.fn()}
        envs={[PROD({ public: true })]}
        takenHostnames={[]}
        onSubmit={onSubmit}
        isSubmitting={false}
        error={new ConnectError("domainregistry: '@' targets are platform targets", Code.InvalidArgument)}
      />
    );
    const error = screen.getByTestId("domain-dialog-error");
    expect(error).toHaveTextContent("Pointing a domain at the status page isn't available on this control plane yet.");
    expect(error).not.toHaveTextContent("domainregistry");
  });

  it("keeps any other target's error as it is", async () => {
    const user = userEvent.setup();
    const { rerender, onSubmit } = setup({ envs: [PROD({ public: true })] });
    await user.type(screen.getByLabelText(/hostname/i), "www.example.com");
    await user.selectOptions(screen.getByLabelText(/^target$/i), "web");
    await user.click(screen.getByRole("button", { name: /add domain/i }));
    rerender(
      <AddDomainDialog open onClose={vi.fn()} envs={[PROD({ public: true })]} takenHostnames={[]} onSubmit={onSubmit} isSubmitting={false} error={new ConnectError("that hostname is held", Code.AlreadyExists)} />
    );
    expect(screen.getByTestId("domain-dialog-error")).toHaveTextContent("that hostname is held");
  });
});
