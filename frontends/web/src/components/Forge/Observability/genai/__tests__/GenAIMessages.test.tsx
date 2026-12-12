// Copyright (c) 2026 Reliant Labs

/**
 * The selected AI step's captured messages (GenAIMessages): read from
 * GenAIContentService only once a step is selected, once per trace, each
 * step showing its own span's items, with honest states for an environment
 * that does not capture, a trace with nothing kept, and a reader without
 * obs:content:read. Never content from span attributes.
 */

import { describe, expect, it, vi } from "vitest";
import { screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { Code, ConnectError } from "@connectrpc/connect";

import type { GenAIContent } from "@/services/controlPlane/observability/genaiContentApi";

import { createFixtureApi } from "../../__fixtures__/fixtureApi";
import { renderPanel } from "../../__tests__/obsTestUtils";
import { AGENT_TRACE_ID, agentTraceSpans } from "../__fixtures__/agentTrace";

vi.mock("uplot", async () => (await import("../../__tests__/obsMocks")).obsMocks.uplot());
vi.mock("@tanstack/react-virtual", async () => (await import("../../__tests__/obsMocks")).obsMocks.virtual());
vi.mock("@rrweb/replay", async () => ({
  Replayer: (await import("../../Sessions/__tests__/fakeReplayer")).FakeReplayer,
}));
vi.mock("@rrweb/replay/dist/style.css", () => ({}));

const NOW = Date.parse("2026-11-27T10:30:00Z");

const item = (spanId: string, index: number, role: string, kind: string, body: string, truncated = false) => ({
  spanId,
  timeMs: NOW,
  category: "messages",
  kind,
  key: "gen_ai.input.messages",
  role,
  index,
  body,
  truncated,
});

const CAPTURED: GenAIContent = {
  state: "captured",
  truncated: false,
  items: [
    item("m1", 1, "assistant", "output", "Here is how to reset it.", true),
    item("m1", 0, "user", "input", "How do I reset my password?"),
    item("m2", 0, "user", "input", "a later turn's prompt"),
  ],
};

function agentApi(content: () => Promise<GenAIContent>) {
  const api = createFixtureApi();
  vi.spyOn(api, "getTrace").mockImplementation(async (req) => ({
    traceId: req.traceId,
    truncated: false,
    spans: agentTraceSpans(NOW - 60_000),
  }));
  const getContent = vi.spyOn(api, "getGenAIContent").mockImplementation(content);
  return { api, getContent };
}

async function selectModelStep(index = 3) {
  const rows = await screen.findAllByTestId("genai-step");
  await userEvent.setup().click(rows[index]!);
  return screen.findByTestId("genai-messages");
}

describe("GenAI messages", () => {
  it("reads nothing until a step is selected, then shows that step's items once per trace", async () => {
    const { api, getContent } = agentApi(async () => CAPTURED);
    renderPanel(api, { view: "traces", trace: AGENT_TRACE_ID });
    await screen.findByTestId("genai-steps");
    expect(getContent).not.toHaveBeenCalled();

    const pane = await selectModelStep();
    const messages = await within(pane).findAllByTestId("genai-message");
    expect(messages.map((m) => m.textContent)).toEqual([
      expect.stringContaining("user"),
      expect.stringContaining("assistant"),
    ]);
    expect(messages[0]).toHaveTextContent("How do I reset my password?");
    expect(within(messages[1]!).getByTestId("genai-message-truncated")).toHaveTextContent("truncated");
    expect(pane).not.toHaveTextContent("a later turn's prompt");
    expect(pane).toHaveTextContent("Content reads are audited.");
    expect(getContent).toHaveBeenCalledTimes(1);
    expect(getContent.mock.calls[0]![0]).toEqual({ orgId: expect.any(String), envId: "env-prod", traceId: AGENT_TRACE_ID });

    // Another step of the same trace: the cached read, not a second audited one.
    const rows = screen.getAllByTestId("genai-step");
    await userEvent.setup().click(rows[6]!);
    await waitFor(() => expect(screen.getByTestId("genai-messages")).toHaveTextContent("a later turn's prompt"));
    expect(getContent).toHaveBeenCalledTimes(1);
    // The content attribute a misconfigured SDK sent is never rendered.
    expect(document.body).not.toHaveTextContent("SSN");
  });

  it("says when the environment does not capture content", async () => {
    const { api } = agentApi(async () => ({ state: "capture-off", items: [], truncated: false }));
    renderPanel(api, { view: "traces", trace: AGENT_TRACE_ID });
    const pane = await selectModelStep();
    expect(await within(pane).findByTestId("genai-messages-capture-off")).toHaveTextContent(
      "Content not captured: this environment does not capture GenAI content",
    );
    expect(document.body).not.toHaveTextContent("SSN");
  });

  it("says when nothing was kept for the trace", async () => {
    const { api } = agentApi(async () => ({ state: "not-captured", items: [], truncated: false }));
    renderPanel(api, { view: "traces", trace: AGENT_TRACE_ID });
    const pane = await selectModelStep();
    expect(await within(pane).findByTestId("genai-messages-not-captured")).toHaveTextContent(
      "Content not captured for this trace (not sampled, or past its retention)",
    );
  });

  it("never reads an unknown state as captured: it says the content is unavailable", async () => {
    const { api } = agentApi(async () => ({ state: "unknown", items: [], truncated: false }));
    renderPanel(api, { view: "traces", trace: AGENT_TRACE_ID });
    const pane = await selectModelStep();
    expect(await within(pane).findByTestId("genai-messages-unavailable")).toHaveTextContent("Captured content is unavailable for this trace.");
    expect(within(pane).queryByTestId("genai-messages-empty")).toBeNull();
  });

  it("says the reader lacks obs:content:read, without a retry", async () => {
    const refusal = new ConnectError("missing scope", Code.PermissionDenied, {
      "x-forge-error-reason": "scope_missing",
      "x-forge-error-scopes": "obs:content:read",
    });
    const { api } = agentApi(async () => {
      throw refusal;
    });
    renderPanel(api, { view: "traces", trace: AGENT_TRACE_ID });
    const pane = await selectModelStep();
    expect(await within(pane).findByTestId("genai-messages-denied")).toHaveTextContent(
      "You don't have permission to read this environment's captured content (obs:content:read)",
    );
    expect(within(pane).queryByTestId("genai-messages-retry")).not.toBeInTheDocument();
    expect(within(pane).queryByTestId("genai-message")).toBeNull();
    // Denied content is never replaced by what the span's attributes carry.
    expect(document.body).not.toHaveTextContent("SSN");
  });

  it("says any other refusal (another org's environment, no membership) is a denial, without content or a retry", async () => {
    const { api } = agentApi(async () => {
      throw new ConnectError("not a member of this environment's org", Code.PermissionDenied);
    });
    renderPanel(api, { view: "traces", trace: AGENT_TRACE_ID });
    const pane = await selectModelStep();
    const error = await within(pane).findByTestId("genai-messages-error");
    expect(error).toHaveTextContent("You can't read this environment's captured content.");
    expect(within(pane).queryByTestId("genai-messages-retry")).not.toBeInTheDocument();
    expect(within(pane).queryByTestId("genai-message")).toBeNull();
    expect(document.body).not.toHaveTextContent("SSN");
  });

  it("never claims a step captured nothing when the trace's read was truncated", async () => {
    const { api } = agentApi(async () => ({ state: "captured", truncated: true, items: [item("m2", 0, "user", "input", "a later turn's prompt")] }));
    renderPanel(api, { view: "traces", trace: AGENT_TRACE_ID });
    const pane = await selectModelStep();
    expect(await within(pane).findByTestId("genai-messages-incomplete")).toHaveTextContent("This step's content is not in this read");
    expect(within(pane).queryByTestId("genai-messages-empty")).toBeNull();
    expect(within(pane).getByTestId("genai-messages-truncated")).toHaveTextContent("More content was captured than one read returns.");
  });

  it("offers a retry for any other failure", async () => {
    let calls = 0;
    const { api, getContent } = agentApi(async () => {
      calls += 1;
      if (calls === 1) throw new ConnectError("down", Code.Unavailable);
      return CAPTURED;
    });
    renderPanel(api, { view: "traces", trace: AGENT_TRACE_ID });
    const pane = await selectModelStep();
    await userEvent.setup().click(await within(pane).findByTestId("genai-messages-retry"));
    expect(await within(screen.getByTestId("genai-messages")).findAllByTestId("genai-message")).toHaveLength(2);
    expect(getContent).toHaveBeenCalledTimes(2);
  });
});
