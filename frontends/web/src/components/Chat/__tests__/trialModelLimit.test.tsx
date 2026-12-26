// Copyright (c) 2026 Reliant Labs

/** What the free trial's AI credit does not include: shown and not pickable in the model pickers, and no dictation. */

import { act, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";

const server = vi.hoisted(() => ({ limited: true }));
vi.mock("../../../lib/connect", async (importOriginal) => {
  const model = (id: string, name: string, extra = {}) => ({
    id: `${id}@reliant`, name, provider: "Reliant", driverId: "reliant",
    canReason: false, supportedThinkingLevels: [], supportsTemperature: true,
    contextWindow: 0n, defaultCompactionThreshold: 0n, maxCompactionThreshold: 0n,
    capabilities: [], tags: [], ...extra,
  });
  return {
    ...(await importOriginal<typeof import("../../../lib/connect")>()),
    connectClient: () => ({
      listAvailableModels: async () => ({ models: [] }),
      listModels: async () => ({
        models: [model("claude-5.5-sonnet", "Claude Sonnet 5.5")],
        unavailableModels: server.limited ? [model("claude-5.5-opus", "Claude Opus 5.5", { unavailableReason: "Add credit to use it" })] : [],
        voiceUnavailableReason: server.limited ? "No voice on the trial" : "",
        total: 1,
        tiers: [],
      }),
    }),
  };
});
vi.mock("../../../lib/orgScope", async (importOriginal) => ({
  ...(await importOriginal<typeof import("../../../lib/orgScope")>()),
  getOrgScope: () => ({ ready: true, orgId: "o1" }),
}));
vi.mock("@tanstack/react-router", () => ({ useNavigate: () => vi.fn() }));
vi.mock("../../Voice/dictationSource", () => ({ useCanDictate: () => true }));
vi.mock("../../Voice/microphone", () => ({ fetchMicrophone: vi.fn(), prepareMicrophone: vi.fn() }));

const { useGlobalDataStore } = await import("../../../store/globalDataStore");
const { useVoiceLimitStore } = await import("../../../store/voiceLimitStore");
const { ModelSettingsPage } = await import("../settings/ModelSettingsPage");
const { ModelSelector } = await import("../ModelSelector");
const { DictateButton } = await import("../../Voice/DictateButton");
const { Dictation } = await import("../../Voice/dictation");

const load = () => act(() => useGlobalDataStore.getState().refetchModels());
const dictate = () => render(<DictateButton dictation={new Dictation(() => ({ finish: async () => {}, close: () => {}, level: () => 0 }), { element: () => null, setValue: () => {} })} />);

beforeEach(async () => {
  server.limited = true;
  useGlobalDataStore.getState().reset();
  await load();
});

describe("a model the free trial does not include", () => {
  it("is kept out of the models anything picks from", () => {
    const { models, unavailableModels } = useGlobalDataStore.getState();
    expect(models.map((m) => m.name)).toEqual(["Claude Sonnet 5.5"]);
    expect(unavailableModels.map((m) => m.name)).toEqual(["Claude Opus 5.5"]);
  });

  it("is listed disabled among the explicit models", async () => {
    const onChange = vi.fn();
    render(<ModelSettingsPage value={{ id: "claude-5.5-sonnet" }} onChange={onChange} onBack={() => {}} onClose={() => {}} />);
    const opus = screen.getByRole("button", { name: /Claude Opus 5\.5/ });
    expect(opus).toBeDisabled();
    await userEvent.click(opus);
    expect(onChange).not.toHaveBeenCalled();
    expect(screen.getByRole("button", { name: /Claude Sonnet 5\.5/ })).toBeEnabled();
  });

  it("is a disabled option with its reason in the model selector", async () => {
    render(<ModelSelector onSelect={vi.fn()} />);
    await userEvent.click(screen.getByLabelText("Model"));
    const opus = screen.getByRole("option", { name: /Claude Opus 5\.5/ });
    expect(opus).toHaveAttribute("aria-disabled", "true");
    expect(opus).toHaveTextContent("Add credit to use it");
  });
});

describe("voice", () => {
  it("is not offered while the server rules it out, and is once it no longer does", async () => {
    dictate();
    expect(screen.queryByTestId("dictate-button")).toBeNull();
    server.limited = false;
    await act(async () => void window.dispatchEvent(new Event("focus")));
    expect(await screen.findByTestId("dictate-button")).toBeInTheDocument();
    expect(useGlobalDataStore.getState().unavailableModels).toEqual([]);
  });

  it("is forgotten with the person", () => {
    act(() => useGlobalDataStore.getState().reset());
    expect(useVoiceLimitStore.getState().reason).toBe("");
  });
});
