// @vitest-environment node
// Copyright (c) 2026 Reliant Labs

/**
 * A BUTTON'S ICON GOES IN AN ICON SLOT, NEVER IN ITS LABEL.
 *
 * forge-ui's Button wraps `children` in a `truncate` label span. An icon
 * passed as a child lands inside that span, and since preflight makes every
 * svg `display: block`, the icon breaks onto a line of its own: "Continue to
 * Gmail" with its external-link icon stacked underneath, clipped by the
 * button's fixed height. The slots exist for this:
 *
 *   leftIcon / rightIcon   an icon beside the label, sized and spaced by the button
 *   icon (+ aria-label)    a square, icon-only button
 *   loading                a width-stable spinner, instead of swapping the label for Loader2
 *
 * So this fails on any forge-ui Button whose children hold a lucide icon or
 * an <svg>, directly or through a fragment, a conditional or a wrapping
 * intrinsic element (`<span><Plus /> Add</span>`).
 */

import { readdirSync, readFileSync, statSync } from "node:fs";
import { join, relative } from "node:path";
import ts from "typescript";
import { describe, expect, it } from "vitest";

const SRC_DIR = join(__dirname, "..");
/** forge's own library, installed verbatim: its internals are not call sites. */
const FORGE_UI_DIR = join(SRC_DIR, "components", "forge-ui");

function sourceFiles(dir: string): string[] {
  const out: string[] = [];
  for (const entry of readdirSync(dir)) {
    const full = join(dir, entry);
    if (statSync(full).isDirectory()) {
      if (entry === "__tests__" || full === FORGE_UI_DIR) continue;
      out.push(...sourceFiles(full));
    } else if (entry.endsWith(".tsx") && !/\.(test|stories)\.tsx$/.test(entry)) {
      out.push(full);
    }
  }
  return out;
}

/** `file:line <Icon>` for every icon inside a forge-ui Button's children. */
export function iconsInButtonLabels(fileName: string, source: string): string[] {
  // Most files import no forge-ui Button: skip them before the (costly) parse.
  // Parsing all of src ran past even a 60s budget on a loaded release gate.
  if (!source.includes("forge-ui/button")) return [];
  const file = ts.createSourceFile(fileName, source, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
  const buttons = new Set<string>();
  const icons = new Set<string>();
  for (const statement of file.statements) {
    if (!ts.isImportDeclaration(statement) || !ts.isStringLiteral(statement.moduleSpecifier)) continue;
    const clause = statement.importClause;
    const from = statement.moduleSpecifier.text;
    if (/forge-ui\/button$/.test(from) && clause?.name) buttons.add(clause.name.text);
    if (from === "lucide-react" && clause?.namedBindings && ts.isNamedImports(clause.namedBindings)) {
      for (const element of clause.namedBindings.elements) icons.add(element.name.text);
    }
  }
  if (buttons.size === 0) return [];

  const isIcon = (tag: string) => tag === "svg" || icons.has(tag);
  const found: string[] = [];
  const report = (node: ts.Node, tag: string) => {
    const { line } = file.getLineAndCharacterOfPosition(node.getStart());
    found.push(`${fileName}:${line + 1} <${tag}>`);
  };

  /** Walk a label's content: through fragments, expressions and intrinsic elements, not into other components. */
  const scanLabel = (node: ts.Node): void => {
    if (ts.isJsxSelfClosingElement(node) || ts.isJsxElement(node)) {
      const tag = (ts.isJsxElement(node) ? node.openingElement.tagName : node.tagName).getText(file);
      if (isIcon(tag)) return report(node, tag);
      if (ts.isJsxElement(node) && /^[a-z]/.test(tag)) node.children.forEach(scanLabel);
      return;
    }
    ts.forEachChild(node, scanLabel);
  };

  const visit = (node: ts.Node): void => {
    if (ts.isJsxElement(node) && buttons.has(node.openingElement.tagName.getText(file))) {
      node.children.forEach(scanLabel);
    }
    ts.forEachChild(node, visit);
  };
  visit(file);
  return found;
}

describe("forge-ui Button labels", () => {
  it("hold no icons: icons go in leftIcon, rightIcon or icon, spinners in loading", () => {
    const offenders = sourceFiles(SRC_DIR).flatMap((path) =>
      iconsInButtonLabels(relative(SRC_DIR, path), readFileSync(path, "utf8")),
    );
    expect(offenders, "an icon in a Button's children wraps onto its own line; use leftIcon/rightIcon/icon/loading").toEqual([]);
    // Parses every .tsx under src: the default budget (15s on the release
    // gate) ran out under load on a tree that passed the run before.
  }, 60_000);

  it("finds an icon however the label nests it", () => {
    const source = `
      import Button from "@/components/forge-ui/button";
      import { Copy, Check, Plus } from "lucide-react";
      import { Thing } from "./thing";
      export const A = () => <Button>Copy <Copy /></Button>;
      export const B = (c: boolean) => <Button>{c ? <Check /> : <Copy />}</Button>;
      export const C = () => <Button><span className="inline-flex"><Plus /> Add</span></Button>;
      export const D = () => <Button>{true && <><svg /> Go</>}</Button>;
      export const E = () => <Button leftIcon={<Plus />}>Add</Button>;
      export const F = () => <Button><Thing icon={<Plus />} /></Button>;
      export const G = () => <Button icon={<Copy />} aria-label="Copy" />;
    `;
    expect(iconsInButtonLabels("x.tsx", source)).toEqual([
      "x.tsx:5 <Copy>",
      "x.tsx:6 <Check>",
      "x.tsx:6 <Copy>",
      "x.tsx:7 <Plus>",
      "x.tsx:8 <svg>",
    ]);
  });
});
