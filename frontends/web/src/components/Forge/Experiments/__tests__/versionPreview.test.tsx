// Copyright (c) 2026 Reliant Labs

/**
 * Each version's own page (changes.yaml preview_url): the template expanded
 * per variant (changeLinks.ts versionPreviewUrl), the Versions table's View
 * link per variant, and the wire reader that carries the field
 * (changesWire.ts), present or not.
 */

import { describe, expect, it } from "vitest";
import { render, screen, within } from "@testing-library/react";

import type { Change, ChangeDeclaration } from "@/services/controlPlane/changes/changesTypes";
import { changeOf } from "@/services/controlPlane/changes/changesWire";

import { Versions } from "../ChangeDetail";
import { versionPreviewUrl } from "../changeLinks";

describe("versionPreviewUrl", () => {
  it("puts the URL-escaped variant name wherever the template says {variant}", () => {
    expect(versionPreviewUrl("https://reliantlabs.io/?hero={variant}", "bold")).toBe("https://reliantlabs.io/?hero=bold");
    expect(versionPreviewUrl("https://{variant}.preview.example.com/p/{variant}", "v2")).toBe("https://v2.preview.example.com/p/v2");
    expect(versionPreviewUrl("http://localhost:5173/?v={variant}", "a b&c")).toBe("http://localhost:5173/?v=a%20b%26c");
  });

  it("is empty for a change with no page, or a template without {variant}", () => {
    expect(versionPreviewUrl("", "bold")).toBe("");
    expect(versionPreviewUrl("https://reliantlabs.io/", "bold")).toBe("");
    expect(versionPreviewUrl("https://reliantlabs.io/?hero={variant}", "")).toBe("");
  });

  it("is empty unless the result is an absolute http(s) URL without credentials", () => {
    expect(versionPreviewUrl("javascript:alert('{variant}')", "bold")).toBe("");
    expect(versionPreviewUrl("data:text/html,{variant}", "bold")).toBe("");
    expect(versionPreviewUrl("/relative?hero={variant}", "bold")).toBe("");
    expect(versionPreviewUrl("https://user:pass@example.com/?hero={variant}", "bold")).toBe("");
    expect(versionPreviewUrl("ftp://example.com/{variant}", "bold")).toBe("");
  });
});

const DECLARATION: ChangeDeclaration = {
  type: "string",
  defaultVariant: "control",
  variants: [
    { name: "control", valueJson: '"Ship any app"' },
    { name: "bold", valueJson: '"Your own software factory"' },
  ],
  description: "",
  previewUrl: "",
};

function change(declaration: ChangeDeclaration): Change {
  return {
    id: "chg-1",
    orgId: "org-1",
    environmentId: "env-prod",
    project: "shop",
    key: "hero-copy",
    description: "",
    mode: "off",
    unit: "visitor",
    audience: null,
    percentBp: 0,
    split: [],
    everyoneVariant: "",
    rolloutVariant: "",
    preview: [],
    metric: null,
    currentRun: null,
    revision: 1,
    createdAt: null,
    updatedAt: null,
    createdBy: "",
    updatedBy: "",
    declaration,
    approvalRequired: false,
    autopilotMayStop: false,
  };
}

function renderVersions(previewUrl: string) {
  const declaration = { ...DECLARATION, previewUrl };
  render(<Versions change={change(declaration)} declaration={declaration} envName="prod" />);
  return screen.getByRole("table", { name: "Versions" });
}

describe("the Versions table's View links", () => {
  it("links each version to its page, in a new tab", () => {
    const table = renderVersions("https://reliantlabs.io/?hero={variant}");
    for (const variant of ["control", "bold"]) {
      const link = within(screen.getByTestId(`version-${variant}`)).getByRole("link", { name: `View ${variant}` });
      expect(link).toHaveAttribute("href", `https://reliantlabs.io/?hero=${variant}`);
      expect(link).toHaveAttribute("target", "_blank");
      expect(link).toHaveAttribute("rel", "noopener noreferrer");
    }
    expect(within(table).getAllByRole("columnheader")).toHaveLength(4);
  });

  it("has no View column when the change declares no page (a backend change)", () => {
    const table = renderVersions("");
    expect(within(table).queryAllByRole("link")).toHaveLength(0);
    expect(within(table).getAllByRole("columnheader").map((th) => th.textContent)).toEqual(["Version", "Value", "Who gets it now"]);
  });

  it("renders no link for a template that is not http(s)", () => {
    const table = renderVersions("javascript:alert('{variant}')");
    expect(within(table).queryAllByRole("link")).toHaveLength(0);
    expect(within(table).getAllByRole("columnheader")).toHaveLength(3);
  });
});

describe("the wire reader", () => {
  const wire = (declaration: Record<string, unknown>) => ({ id: "chg-1", key: "hero-copy", declaration: { type: "string", defaultVariant: "control", variants: [{ name: "control" }], ...declaration } });

  it("reads preview_url when the control plane sends it", () => {
    expect(changeOf(wire({ previewUrl: "https://reliantlabs.io/?hero={variant}" })).declaration?.previewUrl).toBe("https://reliantlabs.io/?hero={variant}");
  });

  it("reads none from a control plane or release without the field", () => {
    expect(changeOf(wire({})).declaration?.previewUrl).toBe("");
  });
});
