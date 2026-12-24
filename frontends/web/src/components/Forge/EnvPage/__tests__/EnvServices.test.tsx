// Copyright (c) 2026 Reliant Labs

/**
 * The environment Overview's Services section: the Services page's table,
 * scoped to this environment, without its sites (the Frontends section lists
 * those, with their addresses).
 */

import { beforeEach, describe, expect, it, vi } from "vitest";
import { fireEvent, render, screen, within } from "@testing-library/react";

vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  useNavigate: () => vi.fn(),
}));
vi.mock("uplot", async () => (await import("../../Observability/__tests__/obsMocks")).obsMocks.uplot());

const row = (name: string, type: "database" | "site", envName: string) => ({
  type,
  key: `${envName}/${name}`,
  name,
  envName,
  kindLabel: type === "site" ? "Static site" : "Managed Postgres",
  tone: "success" as const,
  status: "Live",
  release: "v1.2.0",
  url: type === "site" ? `https://${name}.example.com` : undefined,
});
const live = {
  rows: [] as ReturnType<typeof row>[],
  envsLoading: false,
  listed: {
    isLoading: false,
    isFetching: false,
    data: { workloads: [], jobs: [] } as { workloads: unknown[]; jobs: unknown[] } | undefined,
    error: null as Error | null,
    refetch: vi.fn(),
  },
  red: { isLoading: false },
};
const reads = vi.fn();
vi.mock("../../LiveState/useAppLiveState", () => ({
  useAppLiveState: (...args: unknown[]) => {
    reads(...args);
    return live;
  },
}));

const { EnvServices } = await import("../EnvServices");

const href = (page: { kind: string; name?: string; version?: string }, extra?: { env?: string }) =>
  `/forge/p/shop/${page.kind}${page.name ? `/${page.name}` : ""}${page.version ? `/${page.version}` : ""}${extra?.env ? `?env=${extra.env}` : ""}`;

describe("EnvServices", () => {
  beforeEach(() => {
    live.rows = [];
    live.listed.data = { workloads: [], jobs: [] };
    live.listed.error = null;
    live.listed.refetch.mockClear();
  });

  it.each([false, true])("shows a failed workload read instead of an inventory (hosted rows: %s)", (hasHostedRows) => {
    live.rows = hasHostedRows ? [row("shop-db", "database", "prod")] : [];
    live.listed.data = undefined;
    live.listed.error = new Error("Observability service unavailable");
    render(<EnvServices project="shop" envName="prod" href={href as never} />);
    expect(screen.getByTestId("obs-error-unavailable")).toBeInTheDocument();
    expect(screen.queryByTestId("env-services-empty")).toBeNull();
    expect(screen.queryByTestId("env-services-table")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(live.listed.refetch).toHaveBeenCalledOnce();
  });

  it("keeps the cached inventory visible when a refresh fails", () => {
    live.rows = [row("shop-db", "database", "prod")];
    live.listed.error = new Error("Observability service unavailable");
    render(<EnvServices project="shop" envName="prod" href={href as never} />);
    expect(screen.getByTestId("env-services-table")).toBeInTheDocument();
    expect(screen.queryByTestId("obs-error-unavailable")).toBeNull();
  });

  it("lists this environment's services, not its sites or another environment's rows, each opening scoped to it", () => {
    live.rows = [row("shop-db", "database", "prod"), row("shop-web", "site", "prod"), row("other-db", "database", "staging")];
    render(<EnvServices project="shop" envName="prod" href={href as never} />);
    expect(reads).toHaveBeenCalledWith("shop", "prod", expect.any(String));
    const table = screen.getByTestId("env-services-table");
    expect(within(table).getByTestId("services-row-shop-db")).toBeInTheDocument();
    expect(within(table).queryByTestId("services-row-shop-web")).toBeNull();
    expect(within(table).queryByTestId("services-row-other-db")).toBeNull();
    // A database opens Data, as on the Services page.
    expect(within(table).getByRole("link", { name: "shop-db" })).toHaveAttribute("href", "/forge/p/shop/data?env=prod");
    expect(screen.getByTestId("env-workloads-link")).toHaveAttribute("href", "/forge/p/shop/services?env=prod");
  });

  it("says so when nothing has reported from the environment", () => {
    live.rows = [row("shop-web", "site", "prod")];
    render(<EnvServices project="shop" envName="prod" href={href as never} />);
    expect(screen.getByTestId("env-services-empty")).toHaveTextContent("No service, worker or job has reported from prod yet.");
  });
});
