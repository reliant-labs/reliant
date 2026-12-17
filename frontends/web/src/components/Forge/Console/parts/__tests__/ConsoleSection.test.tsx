// Copyright (c) 2026 Reliant Labs

/** ConsoleSection: one heading recipe, a card or bare frame, and a flush body for tables. */

import { describe, expect, it } from "vitest";
import { render, screen } from "@testing-library/react";

import ConsoleSection from "../ConsoleSection";

describe("ConsoleSection", () => {
  it("is a region named by its text-section heading, with meta beside it and actions after", () => {
    render(
      <ConsoleSection title="Needs attention" meta="3 items" actions={<button type="button">See all</button>} testId="s">
        <p>body</p>
      </ConsoleSection>
    );
    const region = screen.getByRole("region", { name: "Needs attention" });
    expect(region).toBe(screen.getByTestId("s"));
    const heading = screen.getByRole("heading", { level: 2, name: "Needs attention" });
    expect(heading.className).toContain("text-section");
    expect(screen.getByText("3 items").className).toContain("text-meta");
    expect(screen.getByRole("button", { name: "See all" })).toBeTruthy();
    expect(region.innerHTML).not.toContain("justify-between");
  });

  it("is a padded card by default", () => {
    render(
      <ConsoleSection title="Services" testId="s">
        <p data-testid="body">body</p>
      </ConsoleSection>
    );
    const section = screen.getByTestId("s");
    expect(section.dataset.variant).toBe("card");
    expect(section.className).toContain("rounded-xl");
    expect(screen.getByTestId("body").parentElement!.className).toContain("px-4");
  });

  it("drops the body padding when flush, so a table runs to the card's edges", () => {
    render(
      <ConsoleSection title="Runs" flush testId="s">
        <table data-testid="body" />
      </ConsoleSection>
    );
    expect(screen.getByTestId("body").parentElement!.className).not.toContain("px-4");
  });

  it("draws no card when bare", () => {
    render(
      <ConsoleSection title="Environments" variant="bare" testId="s">
        <p data-testid="body">body</p>
      </ConsoleSection>
    );
    const section = screen.getByTestId("s");
    expect(section.className).not.toContain("border");
    expect(section.className).not.toContain("rounded-xl");
    expect(screen.getByTestId("body").parentElement!.className).not.toContain("px-4");
  });

  it("takes a heading level and an anchor id", () => {
    render(
      <ConsoleSection title="Flaky" as="h3" id="flaky">
        <p>body</p>
      </ConsoleSection>
    );
    expect(screen.getByRole("heading", { level: 3, name: "Flaky" })).toBeTruthy();
    expect(screen.getByRole("region", { name: "Flaky" }).id).toBe("flaky");
  });
});
