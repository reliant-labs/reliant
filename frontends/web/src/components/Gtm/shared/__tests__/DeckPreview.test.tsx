// Copyright (c) 2026 Reliant Labs

/**
 * A DECK item's preview: the markdown rendered by RenderDeck into a frame
 * that may run the deck's own script but is never same-origin with the app.
 */

import { cleanup, screen, waitFor } from "@testing-library/react";
import { ConnectError, Code } from "@connectrpc/connect";
import { afterEach, describe, expect, it, vi } from "vitest";

import type { RenderDeckRequest } from "@/gen/reliant/v1/gtm_deck_pb";

import { DECK_SANDBOX, DeckPreview } from "../DeckPreview";
import { renderGtm, TEST_ORG } from "./gtmHarness";

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

describe("DeckPreview", () => {
  it("renders the deck in a sandboxed frame, never same-origin", async () => {
    const render = vi.fn((input: unknown) => {
      const req = input as RenderDeckRequest;
      return { html: `<!doctype html><title>${req.title}</title><p>deck</p>`, slideCount: 3, renderVersion: "gtm-deck-v1" };
    });
    renderGtm(<DeckPreview orgId={TEST_ORG} title="Seed deck" bodyMd={"# A\n\n---\n\n## B\n\n---\n\n## C"} />, { "GtmService.RenderDeck": render });
    const frame = await screen.findByTitle("Deck preview: Seed deck");
    expect(frame.getAttribute("sandbox")).toBe(DECK_SANDBOX);
    expect(DECK_SANDBOX).not.toContain("allow-same-origin");
    expect(frame.getAttribute("srcdoc")).toContain("<p>deck</p>");
    expect(screen.getByText("· 3 slides")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Present" })).toBeInTheDocument();
    expect(render.mock.calls[0][0]).toMatchObject({ orgId: TEST_ORG, title: "Seed deck", bodyMd: "# A\n\n---\n\n## B\n\n---\n\n## C" });
  });

  it("says what is wrong when the deck cannot render, and asks nothing for an empty one", async () => {
    const render = vi.fn(() => {
      throw new ConnectError("body_md: it has no slides", Code.InvalidArgument);
    });
    renderGtm(<DeckPreview orgId={TEST_ORG} title="T" bodyMd={"\n---\n"} />, { "GtmService.RenderDeck": render });
    expect(await screen.findByTestId("gtm-deck-preview-error")).toHaveTextContent("it has no slides");
    cleanup();
    const never = vi.fn();
    renderGtm(<DeckPreview orgId={TEST_ORG} title="T" bodyMd="  " />, { "GtmService.RenderDeck": never });
    expect(await screen.findByText(/Nothing to show yet/)).toBeInTheDocument();
    await waitFor(() => expect(never).not.toHaveBeenCalled());
  });
});
