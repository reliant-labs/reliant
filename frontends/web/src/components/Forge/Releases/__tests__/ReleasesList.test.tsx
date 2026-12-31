// Copyright (c) 2025 Reliant Labs

/**
 * The Releases list against the fixture ledger (releaseFixtures.ts): what is
 * live where (one row of the console's matrix, with Promote), the one-line
 * rows, the DORA strip, the filters, the row menu's env-naming actions, and
 * the empty / loading / error / degraded states.
 */

import { describe, expect, it, vi } from "vitest";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Code, ConnectError } from "@connectrpc/connect";

import { create } from "@bufbuild/protobuf";

import { ListDeployPromotionsResponseSchema } from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import { deployServiceKeys } from "@/hooks/controlplane/deploy-service-hooks_gen";
import { promotionsRequest } from "@/hooks/release-queries";

import { PROMOTIONS, RELEASES, RELEASE_ENVS, createReleasesFixtureApi } from "../__fixtures__/releaseFixtures";
import { Pipeline } from "../ReleasesList";
import { buildReleaseModel } from "../releaseModel";
import { wirePromotion } from "../__fixtures__/releaseFixtureTransport";
import { fixtureObsApi, renderList } from "./releasesTestUtils";

vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  useNavigate: () => vi.fn(),
}));

const V = RELEASES.map((release) => release.version);
const ready = async () => waitFor(() => expect(screen.getByTestId("releases")).toHaveAttribute("data-state", "ready"));
const row = (version: string) => screen.getByTestId(`release-row-${version}`);
const short = (version: string) => version.split("-")[0]!;

describe("the list", () => {
  it("shows what is where: one line per long-lived env, previews in one, and one line per release", async () => {
    renderList(createReleasesFixtureApi());
    await ready();
    const pipeline = screen.getByTestId("releases-pipeline");
    const prod = within(pipeline).getByTestId("pipeline-prod");
    expect(prod).toHaveTextContent(short(V[0]!));
    // Who promoted it is on hover; names arrive from DeliveryInsights (the ledger records only user ids).
    await waitFor(() => expect(prod.querySelector("[title*='promoted by sean']")).not.toBeNull());
    // The scoped environment is a tinted column, not a rule under the cell.
    expect(prod).toHaveAttribute("data-selected", "true");
    expect(within(pipeline).getByRole("columnheader", { name: "prod" })).toHaveAttribute("aria-current", "true");
    // e2e runs an older release than prod: its dot warns, and the newer ones wait for it.
    const e2e = within(pipeline).getByTestId("pipeline-e2e");
    expect(e2e.querySelector("[title*='3 behind prod']")).not.toBeNull();
    expect(e2e).toHaveTextContent("3 newer waiting");
    expect(within(pipeline).getByTestId("pipeline-preview-aggregate")).toHaveTextContent("3 running");

    const table = screen.getByTestId("releases-table");
    expect(within(table).getAllByRole("columnheader").map((th) => th.textContent)).toEqual([
      "Version",
      "Commit",
      "Checks",
      "Live in",
      "Author",
      "Age",
      "Actions",
    ]);
    const live = within(row(V[0]!)).getByTestId(`release-live-${V[0]}`);
    expect(live).toHaveTextContent("prod");
    expect(live).toHaveTextContent("dev");
    expect(within(live).getByTitle("Live in pr-984, pr-986")).toHaveTextContent("2 previews");
    expect(within(row(V[1]!)).getByTestId(`release-live-${V[1]}`)).toHaveTextContent("not live");
  });

  it("promotes the newest release to an environment it waits for, in one click", async () => {
    const user = userEvent.setup();
    const harness = renderList(createReleasesFixtureApi());
    await ready();
    // prod runs the newest release: nothing waits for it.
    expect(within(screen.getByTestId("pipeline-prod")).queryByRole("button", { name: "Promote" })).toBeNull();
    await user.click(screen.getByTestId("pipeline-promote-e2e"));
    expect(harness.promote).toHaveBeenCalledWith({ version: V[0], env: "e2e", intent: "promote" });
  });

  it("disables Promote, saying why, when promoting is impossible here", async () => {
    renderList(createReleasesFixtureApi(), { blocked: "Open the project in Reliant to promote." });
    await ready();
    const promote = screen.getByTestId("pipeline-promote-e2e");
    expect(promote).toBeDisabled();
    expect(promote).toHaveAttribute("title", "Open the project in Reliant to promote.");
  });

  it("carries the commit subject and author, and tags scoped and rolled-back releases", async () => {
    renderList(createReleasesFixtureApi());
    await ready();
    expect(row(V[0]!)).toHaveTextContent(RELEASES[0]!.subject);
    expect(row(V[0]!)).toHaveTextContent("sean");
    expect(row(V[0]!)).toHaveTextContent("scoped: admin-web +1");
    // Current-state scope remains visible, but promotion events live on the release.
    expect(screen.queryByTestId(`release-followup-${V[0]}`)).not.toBeInTheDocument();
    // The row opens the release from its version, named by subject and version.
    const identity = within(row(V[0]!)).getAllByRole("cell")[0];
    expect(identity.querySelector("a")).toHaveTextContent(short(V[0]!));
    expect(identity.querySelector("a")).toHaveAttribute("aria-label", `${RELEASES[0]!.subject} · ${V[0]}`);
    expect(row(V[2]!)).toHaveTextContent("rolled back · prod");
    expect(row(V[2]!)).toHaveTextContent("1/2");
    // A release cut before subjects were recorded says so instead of inventing one.
    expect(row(V[6]!)).toHaveTextContent("No commit subject recorded");
  });

  it("states the scoped environment's delivery figures, each with the server's definition", async () => {
    renderList(createReleasesFixtureApi());
    const dora = await screen.findByTestId("releases-dora");
    await waitFor(() => expect(screen.getByTestId("releases-dora-deployments-figure")).toHaveTextContent("23"));
    expect(screen.getByTestId("releases-dora-deployments")).toHaveTextContent("to prod, 30 days");
    expect(screen.getByTestId("releases-dora-lead-time-figure")).toHaveTextContent("32m");
    expect(screen.getByTestId("releases-dora-change-failure-figure")).toHaveTextContent("8.7%");
    expect(screen.getByTestId("releases-dora-change-failure")).toHaveTextContent("2 of 23 deployments");
    expect(screen.getByTestId("releases-dora-restore-figure")).toHaveTextContent("27m");
    expect(within(dora).getByText("Change failure")).toHaveAttribute("title", "Deployments rolled back within 24 hours.");
  });

  it("says when the delivery figures cannot be read, without failing the page", async () => {
    renderList(createReleasesFixtureApi(), { obs: fixtureObsApi({ getDoraMetrics: async () => Promise.reject(new ConnectError("no", Code.PermissionDenied)) }) });
    expect(await screen.findByTestId("releases-dora-unavailable")).toHaveTextContent("Delivery figures for prod are unavailable right now");
    await ready();
  });

  it("narrows to the releases that ran in the scoped env, and offers the rest", async () => {
    const user = userEvent.setup();
    const harness = renderList(createReleasesFixtureApi(), { env: "e2e" });
    await ready();
    expect(screen.queryByTestId(`release-row-${V[0]}`)).not.toBeInTheDocument();
    expect(screen.getByTestId(`release-row-${V[3]}`)).toBeInTheDocument();
    await user.click(screen.getByTestId("releases-show-hidden"));
    expect(harness.current().every).toBe(true);
    expect(await screen.findByTestId(`release-row-${V[0]}`)).toBeInTheDocument();
    // The segmented control says so, and narrows back in one click.
    expect(screen.getByTestId("releases-chip-env-every")).toHaveAttribute("aria-pressed", "true");
    await user.click(screen.getByTestId("releases-chip-env-ran"));
    expect(harness.current().every).toBeUndefined();
  });

  it("filters by text, author and status, and clears", async () => {
    const user = userEvent.setup();
    const harness = renderList(createReleasesFixtureApi());
    await ready();
    await user.type(screen.getByTestId("releases-filter"), "fluxobserve");
    expect(screen.getAllByTestId(/^release-row-/)).toHaveLength(1);
    await user.click(screen.getByRole("button", { name: /^Clear filters/ }));
    expect(harness.current().q).toBeUndefined();

    await user.click(screen.getByTestId("releases-chip-status"));
    await user.click(screen.getByRole("menuitemradio", { name: "Rolled back" }));
    expect(harness.current().status).toBe("rolled-back");
    // Rolled back anywhere: .063708 in prod, v20261017 in e2e (it ran in prod too, so the scope keeps it).
    expect(screen.getAllByTestId(/^release-row-/).map((tr) => tr.dataset.testid)).toEqual([`release-row-${V[2]}`, `release-row-${V[5]}`]);
    await user.click(screen.getByTestId("releases-chip-author"));
    await user.click(screen.getByRole("menuitemradio", { name: "sean" }));
    expect(harness.current().author).toBe("sean");
    expect(screen.getAllByTestId(/^release-row-/).map((tr) => tr.dataset.testid)).toEqual([`release-row-${V[5]}`]);
    await user.type(screen.getByTestId("releases-filter"), "no such thing");
    expect(await screen.findByTestId("releases-empty-filtered")).toHaveTextContent("No release matches these filters");
  });

  it("uses the pipeline only for current state and Promote, leaving scope selection to the top bar", async () => {
    renderList(createReleasesFixtureApi());
    await ready();
    const pipeline = screen.getByTestId("releases-pipeline");
    expect(within(pipeline).queryAllByRole("button").every((button) => button.textContent === "Promote")).toBe(true);
    expect(pipeline.querySelector("[aria-pressed]")).toBeNull();
    expect(within(pipeline).getByRole("columnheader", { name: "e2e" })).toBeInTheDocument();
    expect(within(pipeline).getAllByRole("link").length).toBeGreaterThan(0);
  });
});

describe("row actions name their environment", () => {
  it("promotes through the target dialog, defaulting to the scoped env", async () => {
    const user = userEvent.setup();
    const harness = renderList(createReleasesFixtureApi());
    await ready();
    await user.click(screen.getByTestId(`release-menu-${V[1]}`));
    await user.click(screen.getByTestId("release-menu-promote"));
    const dialog = await screen.findByTestId("promote-target");
    expect(within(dialog).getAllByText("now 20261018.155157")).toHaveLength(2);
    expect(within(dialog).getByText("now 20261018.052711")).toBeInTheDocument();
    await user.click(screen.getByTestId("promote-target-confirm"));
    expect(harness.promote).toHaveBeenCalledWith({ version: V[1], env: "prod", intent: "promote" });
  });

  it("does not offer an environment the release already runs in", async () => {
    const user = userEvent.setup();
    renderList(createReleasesFixtureApi());
    await ready();
    await user.click(screen.getByTestId(`release-menu-${V[0]}`));
    await user.click(screen.getByTestId("release-menu-promote"));
    const dialog = await screen.findByTestId("promote-target");
    expect(within(dialog).getByRole("radio", { name: /prod/ })).toBeDisabled();
    expect(screen.getByTestId("promote-target-confirm")).toHaveTextContent("Promote to e2e…");
  });

  it("offers a rollback only to an older release, naming the env and what runs there now", async () => {
    const user = userEvent.setup();
    const harness = renderList(createReleasesFixtureApi());
    await ready();
    await user.click(screen.getByTestId(`release-menu-${V[0]}`));
    expect(screen.queryByTestId("release-menu-rollback")).not.toBeInTheDocument();
    await user.click(screen.getByTestId(`release-menu-${V[0]}`));

    await user.click(screen.getByTestId(`release-menu-${V[2]}`));
    const rollback = screen.getByTestId("release-menu-rollback");
    expect(rollback).toHaveTextContent("Roll back prod to this");
    expect(rollback).toHaveTextContent("now 20261018.155157");
    expect(screen.getByTestId("release-menu-compare")).toHaveAttribute("href", expect.stringContaining(`/r/${V[2]}?tab=changes&base=${V[0]}`));
    await user.click(rollback);
    expect(harness.promote).toHaveBeenCalledWith({ version: V[2], env: "prod", intent: "rollback" });
  });

  it("disables promote and rollback, with the reason, when promoting is impossible here", async () => {
    const user = userEvent.setup();
    renderList(createReleasesFixtureApi(), { blocked: "Open the project in Reliant to promote." });
    await ready();
    await user.click(screen.getByTestId(`release-menu-${V[2]}`));
    expect(screen.getByTestId("release-menu-promote")).toBeDisabled();
    expect(screen.getByTestId("release-menu-promote")).toHaveAttribute("title", "Open the project in Reliant to promote.");
    expect(screen.getByTestId("release-menu-rollback")).toBeDisabled();
  });
});

describe("review edge cases", () => {
  it.each([false, true])("keeps a long-lived previews environment separate from the preview aggregate (previews: %s)", async (withPreviews) => {
    const user = userEvent.setup();
    const promote = vi.fn();
    const envs = RELEASE_ENVS
      .filter((env) => env.name === "e2e" || (withPreviews && env.kind === "preview"))
      .map((env) => env.name === "e2e" ? { ...env, name: "previews" } : env);
    const model = buildReleaseModel(RELEASES, envs, new Map());
    render(<Pipeline model={model} env="previews" releaseHref={(version) => `/r/${version}`} promote={{ onPromote: promote, blockedReason: null }} />);

    const live = screen.getByTestId("pipeline-previews");
    expect(live).toHaveTextContent(short(V[3]!));
    expect(live).toHaveAttribute("data-selected", "true");
    expect(within(live).getByRole("link")).toHaveAttribute("href", `/r/${V[3]}`);
    await user.click(within(live).getByRole("button", { name: "Promote" }));
    expect(promote).toHaveBeenCalledWith({ version: V[0], env: "previews", intent: "promote" });
    if (withPreviews) {
      expect(screen.getByTestId("pipeline-preview-aggregate")).toHaveTextContent("3 running");
      expect(screen.getAllByRole("columnheader", { name: "previews" })).toHaveLength(2);
    } else {
      expect(screen.queryByTestId("pipeline-preview-aggregate")).not.toBeInTheDocument();
      expect(screen.getAllByRole("columnheader")).toHaveLength(1);
    }
  });

  it("offers no rollback when the env's live release is outside the loaded list", async () => {
    const user = userEvent.setup();
    // prod runs V[0], which this list does not hold: nothing here is known to be older than it.
    renderList({ ...createReleasesFixtureApi(), listReleases: async () => RELEASES.slice(1) });
    await ready();
    await user.click(screen.getByTestId(`release-menu-${V[2]}`));
    expect(screen.getByTestId("release-menu-promote")).toBeInTheDocument();
    expect(screen.queryByTestId("release-menu-rollback")).not.toBeInTheDocument();
  });

  it("shows a check recorded after the promotion as soon as the ledger has it", async () => {
    const harness = renderList(createReleasesFixtureApi());
    await ready();
    expect(row(V[1]!)).toHaveTextContent("2/2");
    // A gate recorded later changes neither the newest promotion's id nor the ledger's length.
    const ledger = PROMOTIONS["env-prod"]!;
    const index = ledger.findIndex((p) => p.releaseVersion === V[1]);
    const late = { ...ledger[index]!, gates: [...ledger[index]!.gates, { name: "smoke", status: "failed" as const, rawStatus: "", summary: "", url: "", recordedBy: "", finishedAt: new Date().toISOString(), source: "recorded" as const }] };
    act(() => {
      harness.client.setQueryData(
        deployServiceKeys.listPromotions(promotionsRequest("env-prod", null)),
        create(ListDeployPromotionsResponseSchema, { promotions: ledger.map((p, i) => wirePromotion(i === index ? late : p)) }),
      );
    });
    await waitFor(() => expect(row(V[1]!)).toHaveTextContent("2/3"));
  });
});

describe("a check a rollback was let past", () => {
  it("is said in the row and on the environment's dot, never as passed", async () => {
    const skipped = { name: "vulnerabilities", status: "skipped" as const, rawStatus: "", summary: "ROLLBACK (would refuse): not scanned", url: "", recordedBy: "", finishedAt: new Date().toISOString(), source: "claimed" as const };
    const api = createReleasesFixtureApi();
    renderList({
      ...api,
      listPromotions: async (envId) => (await api.listPromotions(envId)).map((p) => (p.releaseVersion === V[0] && p.gates.length ? { ...p, gates: [...p.gates, skipped] } : p)),
    });
    await ready();
    await waitFor(() => expect(row(V[0]!)).toHaveTextContent("2/3 · 1 not determined"));
    expect(within(screen.getByTestId("pipeline-prod")).getByText("Checks: 2 of 3 passed, 1 not determined")).toBeInTheDocument();
  });
});

describe("states", () => {
  it("loads with skeletons at the table's height", async () => {
    renderList(createReleasesFixtureApi({ state: "loading" }));
    expect(screen.getByTestId("releases")).toHaveAttribute("data-state", "loading");
    expect(screen.getByTestId("releases-pipeline-loading")).toBeInTheDocument();
  });

  it("says nothing was cut yet, and how to cut one", async () => {
    renderList(createReleasesFixtureApi({ state: "empty" }));
    await waitFor(() => expect(screen.getByTestId("releases")).toHaveAttribute("data-state", "empty"));
    expect(screen.getByText("No releases yet")).toBeInTheDocument();
    const state = screen.getByTestId("releases-getting-started");
    expect(within(state).getByTestId("releases-getting-started-about")).toHaveTextContent("every build of");
    expect(within(state).getByText("reliant forge env deploy prod")).toBeInTheDocument();
    expect(within(state).getByText("reliant forge env deploy prod --from staging")).toBeInTheDocument();
    // A local environment's missing releases are by design, and the page says so.
    expect(state).toHaveTextContent("A local environment (reliant forge env up) runs your working tree and never has releases");
    expect(within(state).getByTestId("releases-getting-started-docs")).toHaveAttribute("href", "https://docs.reliantlabs.io/forge/environments-and-deploys");
  });

  it("says a local environment has no releases by design, not that none has run yet", async () => {
    // A local environment is never one of the release envs (ReleasesPages drops it).
    renderList(createReleasesFixtureApi(), { env: "laptop", scopeIsLocal: true });
    expect(await screen.findByTestId("releases-local-env")).toHaveTextContent("laptop runs locally from your working tree (forge env up), so it never has releases");
    expect(screen.queryByText(/No release has run in laptop yet/)).not.toBeInTheDocument();
  });

  it("explains a failed read and retries", async () => {
    const user = userEvent.setup();
    renderList(createReleasesFixtureApi({ state: "error" }));
    // forgeRetry retries a transport failure once before saying so.
    const error = await screen.findByTestId("releases-error", undefined, { timeout: 5000 });
    expect(error).toHaveTextContent("The release ledger could not be read");
    await user.click(within(error).getByRole("button", { name: /Try again|Retrying/ }));
  });

  it("falls back to the live view when promotion history is unreadable, and says so", async () => {
    renderList(createReleasesFixtureApi({ promotionsFail: true }));
    await ready();
    // Each env's promotion read fails on its own (after forgeRetry's retry),
    // so the note appears with the first and names the rest as they fail:
    // wait for the whole list, not just the note.
    await waitFor(
      () => expect(screen.getByTestId("releases-ledger-failed")).toHaveTextContent("prod, e2e, dev"),
      { timeout: 5000 },
    );
    expect(within(row(V[0]!)).getByTestId(`release-live-${V[0]}`)).toHaveTextContent("prod");
  });
});
