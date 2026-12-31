/**
 * GitHubConnectStep's confirm phase: one way back to the repository picker.
 *
 * The phase had three "back" controls: "Change repo" on the selected card,
 * a "Back to repos" link under the button doing exactly the same, and the
 * wizard footer's Back (OnboardingPage), which leaves the step. Two controls
 * for one action is a duplicated path; this pins the one that stays.
 */
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Code, ConnectError } from "@connectrpc/connect";
import { beforeEach, describe, expect, it, vi } from "vitest";

import type { LaunchPlan } from "../types";

const mocks = vi.hoisted(() => ({
  addRepoProject: vi.fn(),
}));

vi.mock("@tanstack/react-router", () => ({ useNavigate: () => vi.fn() }));
vi.mock("@/lib/event-context", () => ({ useEventBus: () => ({ emit: vi.fn() }) }));
vi.mock("@/hooks/useOnboardingQueries", () => ({
  useCompleteOnboarding: () => ({ mutateAsync: vi.fn(async () => ({})) }),
}));
vi.mock("@/hooks/project-queries", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/hooks/project-queries")>()),
  fetchProjects: vi.fn(async () => []),
}));
vi.mock("../useCommitLaunchPlan", () => ({
  useCommitLaunchPlan: () => ({ commit: null, runCommit: vi.fn(), retry: vi.fn() }),
}));
vi.mock("../useOnboardingComplete", () => ({ finalizeOnboardingSideEffects: vi.fn() }));
vi.mock("../leaveOnboarding", () => ({ leaveOnboarding: vi.fn() }));
vi.mock("../analytics", () => ({ markOnboardingFinalized: vi.fn() }));
vi.mock("../addRepoProject", () => ({ addRepoProject: mocks.addRepoProject }));
// The machine the clone needs has its own test (repoStepMachine.test.tsx).
vi.mock("../machineForClone", () => ({ ensureMachineForClone: vi.fn(async () => "d-1") }));
vi.mock("@/lib/github-connect", () => ({ connectGitHub: vi.fn(async () => ({ kind: "redirecting" })) }));
vi.mock("@/components/Projects/RepoSelector", () => ({
  RepoSelector: ({ onSelect }: { onSelect: (repo: unknown) => void }) => (
    <button
      type="button"
      onClick={() =>
        onSelect({
          fullName: "octo/app",
          cloneUrl: "https://github.com/octo/app.git",
          defaultBranch: "main",
          description: "",
          private: false,
        })
      }
    >
      pick octo/app
    </button>
  ),
}));

import { GitHubConnectStep } from "../steps/GitHubConnectStep";

const PLAN: Partial<LaunchPlan> = {
  compute: "cloud_paid",
  modelProvider: "anthropic",
  intent: "existing_codebase",
};

async function renderConfirm() {
  render(<GitHubConnectStep plan={PLAN} updatePlan={vi.fn()} onNext={vi.fn()} onBack={vi.fn()} />);
  await userEvent.click(screen.getByRole("button", { name: "pick octo/app" }));
  expect(screen.getByRole("heading", { name: "Confirm your selection" })).toBeInTheDocument();
}

beforeEach(() => {
  vi.clearAllMocks();
});

describe("GitHubConnectStep confirm phase", () => {
  it("offers one way back to the picker, and it works", async () => {
    await renderConfirm();
    expect(screen.queryByRole("button", { name: /back to repos/i })).not.toBeInTheDocument();

    await userEvent.click(screen.getByRole("button", { name: "Change repo" }));
    expect(screen.getByRole("heading", { name: "Choose a repository" })).toBeInTheDocument();
  });

  it("asks to reconnect for the copy it was about to make, not for listing repositories", async () => {
    mocks.addRepoProject.mockRejectedValueOnce(
      new ConnectError("no git credential found for provider github", Code.FailedPrecondition),
    );
    await renderConfirm();
    await userEvent.click(screen.getByRole("button", { name: "Clone and continue" }));

    expect(await screen.findByRole("button", { name: /Reconnect GitHub/ })).toBeInTheDocument();
    expect(screen.getByText(/then copy this repository/)).toBeInTheDocument();
    expect(screen.queryByText(/list your repositories/)).not.toBeInTheDocument();
  });
});
