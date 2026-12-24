// Copyright (c) 2026 Reliant Labs

/**
 * THE CONSOLE PAGE HEADER (severalSectionContext.tsx): one recipe for a
 * one-app page and a group page. The title row is forge-ui's compact
 * PageHeader, the facts are one muted line joined by `·`, the status is an
 * amber dot with the words in ink, and the subtitle and a group's rows sit
 * under the title row, never on it.
 */

import { cleanup, render, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it } from "vitest";

import { AttentionFact, ConsolePageHeader, factsOf, InProjectSection } from "../severalSectionContext";

afterEach(cleanup);

describe("ConsolePageHeader", () => {
  it("draws the title row, then the subtitle and the rows below it", () => {
    const { container } = render(
      <ConsolePageHeader
        density="compact"
        title="Overview"
        subtitle="How the app is doing right now"
        meta={
          <>
            <span>3 services</span>
            <span>1 job</span>
          </>
        }
        attention={2}
        controls={<button type="button">Range</button>}
        below={<p data-testid="row-below">filter</p>}
        testId="hdr"
      />,
    );
    const header = screen.getByTestId("hdr");
    const [titleRow, subtitle, below] = Array.from(header.children);
    expect(within(titleRow as HTMLElement).getByRole("heading", { level: 1, name: "Overview" })).toHaveClass("text-title");
    expect(within(titleRow as HTMLElement).getByRole("button", { name: "Range" })).toBeInTheDocument();
    // The sentence is its own row, not a fact on the title's baseline.
    expect(within(titleRow as HTMLElement).queryByText("How the app is doing right now")).toBeNull();
    expect(subtitle).toHaveTextContent("How the app is doing right now");
    expect(below).toBe(screen.getByTestId("row-below"));

    const facts = screen.getByTestId("console-header-facts");
    expect(facts).toHaveClass("text-ui", "text-ink-muted");
    // Each fact in its own span (the `·` is a separator drawn between shown spans); the status last.
    expect(Array.from(facts.children).map((fact) => fact.textContent)).toEqual(["3 services", "1 job", "2 need attention"]);
    expect(container.querySelector("[data-console-header]")).toBe(header);
  });

  it("draws the status as an amber dot with the words in ink, and nothing at 0", () => {
    render(<AttentionFact count={1} />);
    const fact = screen.getByTestId("header-attention");
    expect(fact).toHaveTextContent("1 needs attention");
    expect(fact).toHaveClass("text-ink");
    expect(fact.querySelector(".bg-warning")).not.toBeNull();
    expect(fact.querySelector("[class*='text-warning']")).toBeNull();
    cleanup();

    render(<ConsolePageHeader density="compact" title="Services" attention={0} />);
    expect(screen.queryByTestId("header-attention")).toBeNull();
    expect(screen.queryByTestId("console-header-facts")).toBeNull();
  });

  it("keeps the default density as forge-ui draws it", () => {
    render(<ConsolePageHeader title="Releases" subtitle="Every version" />);
    expect(screen.getByRole("heading", { level: 1, name: "Releases" })).toBeInTheDocument();
    expect(document.querySelector("[data-console-header]")).toBeNull();
  });

  it("in one project's section of a page across several keeps only the facts, the status and the controls", () => {
    render(
      <InProjectSection.Provider value={{ key: "shop", app: "shop", name: "shop", deployed: true } as never}>
        <ConsolePageHeader density="compact" title="Services" meta={<span>3 running</span>} attention={1} />
      </InProjectSection.Provider>,
    );
    expect(screen.queryByRole("heading", { level: 1 })).toBeNull();
    const section = screen.getByTestId("several-section-header");
    expect(section).toHaveTextContent("3 running");
    expect(within(section).getByTestId("header-attention")).toHaveTextContent("1 needs attention");
  });
});

describe("factsOf", () => {
  it("splits a fragment (and nested fragments) into facts and drops the empty ones", () => {
    const facts = factsOf(
      <>
        <span>a</span>
        {false}
        <>
          <span>b</span>
          {null}
        </>
        c
      </>,
    );
    expect(facts).toHaveLength(3);
  });
});
