// Copyright (c) 2025 Reliant Labs

/**
 * The banner says what the control plane sends about a claimed app without
 * billing: the date ahead, a date that passed with nothing paused yet, and
 * paused. Billing is offered only to someone who can set it up.
 */

import { beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

import type { CloudEnv } from "@/services/forge/cloudEnvs";
import { formatAbsoluteTime } from "@/lib/relativeTime";

let envs: Partial<CloudEnv>[] | undefined;
let authority: "admin" | "member" | "unknown" = "admin";

vi.mock("@/hooks/forge-queries", () => ({ useCloudEnvironments: () => ({ data: envs && { envs } }) }));
vi.mock("../../orgAuthority", () => ({ useOrgAuthority: () => authority }));

import { ClaimedPauseBanner } from "../ClaimedPauseBanner";

const HOUR = 3_600_000;
const at = (hours: number) => new Date(Date.now() + hours * HOUR).toISOString();

function show(claimedPause: CloudEnv["claimedPause"]) {
  envs = [{ id: "env_other", claimedPause: { pauseAt: at(1), pausedAt: at(0) } }, { id: "env_1", claimedPause }];
  const onSetUpBilling = vi.fn();
  const view = render(<ClaimedPauseBanner forgeProject="shop" environmentId="env_1" onSetUpBilling={onSetUpBilling} />);
  return { ...view, onSetUpBilling };
}

beforeEach(() => {
  authority = "admin";
});

describe("ClaimedPauseBanner", () => {
  it("renders nothing without a date, whatever another environment has", () => {
    expect(show(undefined).container).toBeEmptyDOMElement();
  });

  it("renders nothing while the environments are not known", () => {
    envs = undefined;
    const { container } = render(<ClaimedPauseBanner forgeProject="shop" environmentId="env_1" onSetUpBilling={() => {}} />);
    expect(container).toBeEmptyDOMElement();
  });

  it("names the date ahead, what is kept, and that billing elsewhere does not count", async () => {
    const pauseAt = at(48);
    const { onSetUpBilling } = show({ pauseAt });
    expect(screen.getByRole("heading")).toHaveTextContent(`Servers and databases pause on ${formatAbsoluteTime(pauseAt)}`);
    const banner = screen.getByTestId("claimed-pause-banner");
    expect(banner).toHaveAttribute("data-paused", "false");
    expect(banner).toHaveTextContent("Set it up to keep them running. Your data is kept, and a static site stays online.");
    expect(banner).toHaveTextContent("if you have it in another one, it does not cover this one");
    await userEvent.click(screen.getByTestId("claimed-pause-set-up-billing"));
    expect(onSetUpBilling).toHaveBeenCalledTimes(1);
  });

  it("does not claim a pause when the date passed and nothing is paused yet", () => {
    show({ pauseAt: at(-1) });
    expect(screen.getByRole("heading")).toHaveTextContent("Servers and databases are about to pause");
    expect(screen.getByTestId("claimed-pause-banner")).toHaveAttribute("data-paused", "false");
  });

  it("says paused, and that they need billing to run again", () => {
    show({ pauseAt: at(-2), pausedAt: at(-1) });
    expect(screen.getByRole("heading")).toHaveTextContent("Servers and databases are paused");
    expect(screen.getByTestId("claimed-pause-banner")).toHaveTextContent("Set it up to run them again. Your data is kept, and a static site stays online.");
  });

  it("tells a member who can set up billing, and offers no button", () => {
    authority = "member";
    show({ pauseAt: at(48) });
    expect(screen.getByTestId("claimed-pause-banner")).toHaveTextContent("Only an organization owner or admin can set up billing");
    expect(screen.queryByTestId("claimed-pause-set-up-billing")).not.toBeInTheDocument();
  });
});
