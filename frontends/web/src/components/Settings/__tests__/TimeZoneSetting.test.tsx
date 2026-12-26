// Copyright (c) 2026 Reliant Labs

/**
 * Settings › Automations › Time zone: the user-level `timezone` setting, read
 * and written over SettingsService, against a mocked transport.
 */

import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";

import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import { serviceHandlers } from "@/test/serviceTransport";
import { TimeZoneSetting } from "../TimeZoneSetting";

const listSettings = vi.fn();
const batchUpsertSettings = vi.fn();
let browserZone = "America/Chicago";

beforeEach(() => {
  setTransport(mockTransport(serviceHandlers("SettingsService", { listSettings, batchUpsertSettings })));
  listSettings.mockReset().mockResolvedValue({ settings: [] });
  batchUpsertSettings.mockReset().mockImplementation(async (request: { settings: { key: string; value: string }[] }) => {
    listSettings.mockResolvedValue({ settings: request.settings });
    return { settings: request.settings };
  });
  browserZone = "America/Chicago";
  const resolved = new Intl.DateTimeFormat().resolvedOptions();
  vi.spyOn(Intl.DateTimeFormat.prototype, "resolvedOptions").mockImplementation(() => ({ ...resolved, timeZone: browserZone }));
});

afterEach(() => {
  setTransport(null);
  vi.restoreAllMocks();
});

function renderSetting() {
  const queryClient = new QueryClient({ defaultOptions: { queries: { retry: false }, mutations: { retry: false } } });
  return render(
    <QueryClientProvider client={queryClient}>
      <TimeZoneSetting />
    </QueryClientProvider>,
  );
}

const sent = () => batchUpsertSettings.mock.calls[0]![0] as { projectId?: string; settings: { key: string; value: string }[] };

describe("TimeZoneSetting", () => {
  it("suggests the browser's zone while unset, and saves it account-wide", async () => {
    renderSetting();
    await userEvent.click(await screen.findByRole("button", { name: "Use America/Chicago" }));

    await waitFor(() => expect(batchUpsertSettings).toHaveBeenCalledTimes(1));
    expect(sent().settings).toMatchObject([{ key: "timezone", value: "America/Chicago" }]);
    expect(sent().projectId).toBeUndefined();
    expect(await screen.findByRole("button", { name: /^Time zone, Central Time/ })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /^Use / })).not.toBeInTheDocument();
  });

  it("shows the stored zone, and searches every zone to change it", async () => {
    listSettings.mockResolvedValue({ settings: [{ key: "timezone", value: "Europe/Berlin" }] });
    const user = userEvent.setup();
    renderSetting();

    await user.click(await screen.findByRole("button", { name: /^Time zone, Central European/ }));
    // The setting is the person's zone itself, so it cannot be set to "your time zone".
    expect(screen.queryByRole("option", { name: /Your time zone/ })).not.toBeInTheDocument();
    await user.type(screen.getByRole("combobox", { name: "Search time zones" }), "Asia/Tokyo");
    await user.keyboard("{Enter}");

    await waitFor(() => expect(batchUpsertSettings).toHaveBeenCalledTimes(1));
    expect(sent().settings).toMatchObject([{ key: "timezone", value: "Asia/Tokyo" }]);
  });

  it("shows the zone the server saved even when moving the schedules failed", async () => {
    listSettings.mockResolvedValue({ settings: [{ key: "timezone", value: "Europe/Berlin" }] });
    batchUpsertSettings.mockImplementation(async (request: { settings: { key: string; value: string }[] }) => {
      listSettings.mockResolvedValue({ settings: request.settings });
      throw new ConnectError("your time zone is saved, but some automations have not moved to it yet: save it again to retry", Code.Unavailable);
    });
    const user = userEvent.setup();
    renderSetting();

    await user.click(await screen.findByRole("button", { name: /^Time zone, Central European/ }));
    await user.type(screen.getByRole("combobox", { name: "Search time zones" }), "Asia/Tokyo");
    await user.keyboard("{Enter}");

    expect(await screen.findByRole("alert")).toHaveTextContent("save it again to retry");
    expect(await screen.findByRole("button", { name: /^Time zone, Japan/ })).toBeInTheDocument();
  });

  it("says why the server refused a zone, and keeps the stored one", async () => {
    listSettings.mockResolvedValue({ settings: [{ key: "timezone", value: "Europe/Berlin" }] });
    batchUpsertSettings.mockRejectedValue(new ConnectError("unknown IANA time zone: Asia/Tokyo", Code.InvalidArgument));
    const user = userEvent.setup();
    renderSetting();

    await user.click(await screen.findByRole("button", { name: /^Time zone, Central European/ }));
    await user.type(screen.getByRole("combobox", { name: "Search time zones" }), "Asia/Tokyo");
    await user.keyboard("{Enter}");

    expect(await screen.findByRole("alert")).toHaveTextContent("unknown IANA time zone: Asia/Tokyo");
    expect(screen.getByRole("button", { name: /^Time zone, Central European/ })).toBeInTheDocument();
  });
});
