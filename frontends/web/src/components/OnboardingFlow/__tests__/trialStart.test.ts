/**
 * Where a claimed trial goes (straight to a chat), how Back undoes it, what
 * the commit does with it, and what a refused machine says.
 */
import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, it, vi } from "vitest";

import { formatResumeError } from "@/lib/daemon-resume";
import { commitLaunchPlan } from "../commitLaunchPlan";
import { describeOnboardingFailure } from "../onboardingErrors";
import { backClears, BACK_CLEARS, deriveStep, getStepsForPlan } from "../stepConfig";
import type { LaunchPlan } from "../types";

const facts = { computeEligible: false, walletFunded: false, reliantBillingAvailable: true };
const claimed: Partial<LaunchPlan> = {
  compute: "cloud_free_trial",
  intent: "chat",
  computeSettled: true,
};

describe("a claimed trial", () => {
  it("with credit goes straight to finishing: no payment or project question", () => {
    const plan: Partial<LaunchPlan> = { ...claimed, modelProvider: "reliant_credits", creditSettled: true };
    expect(deriveStep(plan, facts)).toBe("finish");
    expect(getStepsForPlan(plan, facts)).toEqual(["compute", "model", "finish"]);
  });

  it("without credit asks for a model, then finishes", () => {
    expect(deriveStep(claimed, facts)).toBe("model");
    expect(deriveStep({ ...claimed, modelProvider: "anthropic" }, facts)).toBe("finish");
  });

  it("is undone whole by Back", () => {
    const fields = backClears("finish", claimed);
    expect(fields).toEqual(expect.arrayContaining(["compute", "modelProvider", "intent", "computeSettled"]));
  });

  it("leaves every other plan's steps and Back as they were", () => {
    const paid: Partial<LaunchPlan> = { compute: "cloud_paid", modelProvider: "anthropic" };
    expect(deriveStep({ ...paid, computeSettled: true }, facts)).toBe("project-choice");
    expect(backClears("model", paid)).toBe(BACK_CLEARS.model);
  });
});

const refused = (reason: string) =>
  new ConnectError("server text", Code.ResourceExhausted, { "x-forge-error-reason": reason });

describe("a trial machine refused at create or wake", () => {
  it.each([
    ["sandbox_trial_one_machine", "covers one sandbox. Delete it"],
    ["sandbox_trial_all_in_use", "in use. Try again later, use the desktop app (free)"],
  ])("%s has its own sentence", (reason, copy) => {
    expect(describeOnboardingFailure(refused(reason), "fallback")).toContain(copy);
    expect(formatResumeError(refused(reason))).toContain(copy);
  });
});

it("leaves an unverified email met elsewhere (an invitation) to say its own thing", () => {
  const err = new ConnectError("verify your email to accept", Code.PermissionDenied, {
    "x-forge-error-reason": "email_unverified",
  });
  expect(describeOnboardingFailure(err, "fallback")).toBe("verify your email to accept");
  expect(formatResumeError(err)).not.toContain("sandbox");
});

describe("committing a claimed trial", () => {
  const deps = () => ({
    isAnonymous: () => false,
    grantAiAccess: vi.fn(async () => ({ synced: true })),
    getComputeEligibility: async () => ({ eligible: true, allowedDaemonSizes: ["m"] }),
    listDaemons: async () => ({ daemons: [] }),
    createDaemon: vi.fn(async (_: { size: number }) => "daemon-1"),
    resumeDaemon: vi.fn(async () => {}),
    sleep: async () => {},
  });

  it("with credit: connects Reliant AI, then creates one M sandbox", async () => {
    const d = deps();
    const result = await commitLaunchPlan(
      { ...claimed, modelProvider: "reliant_credits", commitKey: "trial-with-credit" },
      d,
    );
    expect(d.grantAiAccess).toHaveBeenCalledTimes(1);
    expect(d.createDaemon).toHaveBeenCalledWith(expect.objectContaining({ size: 8 }));
    expect(result.status).toBe("complete");
  });

  it("on their own key: never connects Reliant AI", async () => {
    const d = deps();
    await commitLaunchPlan({ ...claimed, modelProvider: "anthropic", commitKey: "trial-own-key" }, d);
    expect(d.grantAiAccess).not.toHaveBeenCalled();
    expect(d.createDaemon).toHaveBeenCalledTimes(1);
  });
});
