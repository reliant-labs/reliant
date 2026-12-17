// Copyright (c) 2026 Reliant Labs

/**
 * An app's face (ProjectMark.tsx): a stable colour from the data palette, the
 * letter legible on it in light and dark, and two letters where initials
 * collide in a scope.
 */

import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { MARK_FOREGROUND, MARK_HUES, markHue, markHues, markInitials, ProjectMark, ProjectMarkScope } from "./ProjectMark";

const here = path.dirname(fileURLToPath(import.meta.url));
const PALETTE_CSS = fs.readFileSync(path.resolve(here, "../../themes/chart-palette.css"), "utf-8");

function block(selector: string): string {
  const start = PALETTE_CSS.search(new RegExp(`^${selector.replace(".", "\\.")}\\s*\\{`, "m"));
  expect(start, `missing ${selector}`).toBeGreaterThanOrEqual(0);
  return PALETTE_CSS.slice(PALETTE_CSS.indexOf("{", start) + 1, PALETTE_CSS.indexOf("}", start));
}

function rgbOf(body: string, token: string): [number, number, number] {
  const match = body.match(new RegExp(`${token}:\\s*([^;]+);`));
  expect(match, `${token} not declared`).not.toBeNull();
  const [h, s, l] = match![1]!.trim().split(/\s+/).map((part) => parseFloat(part)) as [number, number, number];
  const a = (s / 100) * Math.min(l / 100, 1 - l / 100);
  const f = (n: number) => {
    const k = (n + h / 30) % 12;
    return l / 100 - a * Math.max(-1, Math.min(k - 3, Math.min(9 - k, 1)));
  };
  return [f(0), f(8), f(4)];
}

function contrast(a: [number, number, number], b: [number, number, number]): number {
  const lum = (rgb: [number, number, number]) => {
    const [r, g, bl] = rgb.map((c) => (c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4)) as [number, number, number];
    return 0.2126 * r + 0.7152 * g + 0.0722 * bl;
  };
  const [x, y] = [lum(a), lum(b)].sort((p, q) => q - p) as [number, number];
  return (x + 0.05) / (y + 0.05);
}

describe("the mark's colour", () => {
  it.each([
    [":root", "light"],
    [".dark", "dark"],
  ])("holds the letter at 4.5:1 on every mark hue in %s (%s)", (selector) => {
    const body = block(selector);
    const letter = rgbOf(body, MARK_FOREGROUND);
    for (const hue of MARK_HUES) expect(contrast(rgbOf(body, hue), letter), `${hue} in ${selector}`).toBeGreaterThanOrEqual(4.5);
  });

  it("is dealt from the data palette, never brand blue (action, link and focus)", () => {
    expect(MARK_HUES).toEqual(["--chart-2", "--chart-3", "--chart-4", "--chart-5", "--chart-6"]);
  });

  it("is the app's for good: the same key always takes the same hue, and keys spread over the palette", () => {
    expect(markHue("proj-shop")).toBe(markHue("proj-shop"));
    const dealt = new Set(Array.from({ length: 40 }, (_, i) => markHue(`project-${i}`)));
    expect(dealt.size).toBe(MARK_HUES.length);
  });

  it("never repeats a colour in a scope of five or fewer, whatever order it is drawn in", () => {
    // The fixture group's ids: shop and billing hash to the same hue on their own.
    const keys = ["gc-proj-shop", "gc-proj-billing", "gc-proj-search", "gc-proj-ledger"];
    expect(markHue("gc-proj-shop")).toBe(markHue("gc-proj-billing"));
    const hues = markHues(keys);
    expect(new Set(hues.values()).size).toBe(keys.length);
    expect(markHues([...keys].reverse())).toEqual(hues);
    // The first by key keeps its own hue; only the later one moves.
    expect(hues.get("gc-proj-billing")).toBe(markHue("gc-proj-billing"));
    const many = Array.from({ length: 9 }, (_, i) => `p-${i}`);
    expect(new Set(markHues(many.slice(0, 5)).values()).size).toBe(5);
    expect(markHues(many).size).toBe(9);
  });

  it("paints a known project in its hue, and stays a neutral wash for one it cannot key", () => {
    render(
      <>
        <ProjectMark name="shop" id="proj-shop" />
        <ProjectMark name="docs" />
      </>,
    );
    const [keyed, unkeyed] = screen.getAllByTestId("project-mark");
    expect(keyed).toHaveAttribute("data-hue", markHue("proj-shop"));
    expect(keyed!.style.backgroundColor).toBe(`hsl(var(${markHue("proj-shop")}))`);
    expect(unkeyed).not.toHaveAttribute("data-hue");
    expect(unkeyed!.className).toContain("bg-foreground/[0.08]");
  });
});

describe("the mark's letters", () => {
  it("takes two letters only where another project in scope shares the initial", () => {
    const scope = ["shop", "billing", "search", "ledger"];
    expect(markInitials("shop", scope)).toBe("Sh");
    expect(markInitials("search", scope)).toBe("Se");
    expect(markInitials("billing", scope)).toBe("B");
    expect(markInitials("shop")).toBe("S");
    // The group's own name is not one of its projects: one letter.
    expect(markInitials("Storefront", scope)).toBe("S");
    expect(markInitials("  ")).toBe("?");
  });

  it("reads the scope it is drawn in, and keys a name-only mark by the scope's one project of that name", () => {
    render(
      <ProjectMarkScope
        projects={[
          { key: "proj-shop", name: "shop" },
          { key: "proj-search", name: "search" },
        ]}
      >
        <ProjectMark name="shop" />
        <ProjectMark name="search" id="proj-search" />
      </ProjectMarkScope>,
    );
    const [shop, search] = screen.getAllByTestId("project-mark");
    expect(shop).toHaveTextContent("Sh");
    expect(search).toHaveTextContent("Se");
    expect(shop).toHaveAttribute("data-hue", markHues(["proj-shop", "proj-search"]).get("proj-shop"));
    expect(shop!.getAttribute("data-hue")).not.toBe(search!.getAttribute("data-hue"));
  });
});
