/**
 * A file path an agent writes is a file link wherever it sits in the
 * message: running prose, inline code, a table cell, a list item, a markdown
 * link. The owner could not open
 * "/home/workspace/.reliant/scratch/<chat>/assistant/DECISIONS.md" written in
 * a table cell and in a sentence: prose was never scanned for paths, and the
 * links that did render were drawn dead (FileLink.test.tsx).
 */
import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import type { ParsedFilePath } from "../../../lib/filePath";
import { MarkdownRenderer, filePathOfHref } from "../MarkdownRenderer";

vi.mock("../../../lib/open-link", () => ({ openLink: vi.fn() }));

// FileLink pulls in the file-opener stack; a marker records what it was given.
vi.mock("../FileLink", () => ({
  FileLink: ({ path, children }: { path: string | ParsedFilePath; children?: React.ReactNode }) => (
    <span data-testid="file-link" data-path={typeof path === "string" ? path : path.fullPath}>
      {children ?? (typeof path === "string" ? path : path.path)}
    </span>
  ),
}));

const SCRATCH = "/home/workspace/.reliant/scratch/e0032190-5df1-5643-917c-4e000c1dca28/assistant/DECISIONS.md";

function linkedPaths(): string[] {
  return screen.queryAllByTestId("file-link").map((el) => el.getAttribute("data-path") ?? "");
}

describe("MarkdownRenderer file paths", () => {
  it("links an absolute path in prose, outside the project", () => {
    render(<MarkdownRenderer content={`The decisions are in ${SCRATCH} for review.`} />);
    expect(linkedPaths()).toEqual([SCRATCH]);
    // Shown as written: the sentence reads the same.
    expect(screen.getByTestId("file-link")).toHaveTextContent(SCRATCH);
  });

  it("links a ~ path in prose", () => {
    render(<MarkdownRenderer content="Notes: ~/.reliant/scratch/c1/notes.md" />);
    expect(linkedPaths()).toEqual(["~/.reliant/scratch/c1/notes.md"]);
  });

  it("keeps the :line of a path in prose", () => {
    render(<MarkdownRenderer content="Fails at /repo/internal/app/server.go:42 today" />);
    expect(linkedPaths()).toEqual(["/repo/internal/app/server.go:42"]);
  });

  it("links a path inside the project in prose", () => {
    render(<MarkdownRenderer content="Edit ./src/app.tsx and /workspace/src/main.ts" />);
    expect(linkedPaths()).toEqual(["./src/app.tsx", "/workspace/src/main.ts"]);
  });

  it("links an absolute path in inline code", () => {
    render(<MarkdownRenderer content={`See \`${SCRATCH}\`.`} />);
    expect(linkedPaths()).toEqual([SCRATCH]);
  });

  it("links paths in a table cell, in inline code and in plain text", () => {
    const content = [
      "| File | Why |",
      "| --- | --- |",
      `| \`${SCRATCH}\` | decisions |`,
      "| ~/.reliant/scratch/c1/PLAN.md | the plan |",
    ].join("\n");
    const { container } = render(<MarkdownRenderer content={content} />);
    const cells = container.querySelectorAll("td [data-testid='file-link']");
    expect(Array.from(cells, (el) => el.getAttribute("data-path"))).toEqual([
      SCRATCH,
      "~/.reliant/scratch/c1/PLAN.md",
    ]);
  });

  it("links a path in a list item", () => {
    const { container } = render(<MarkdownRenderer content={`- wrote ${SCRATCH}\n- done`} />);
    expect(container.querySelector("li [data-testid='file-link']")?.getAttribute("data-path")).toBe(SCRATCH);
  });

  it("opens a markdown link to a file as a file, with its text", () => {
    render(<MarkdownRenderer content={`Read [the decisions](${SCRATCH}:3).`} />);
    expect(linkedPaths()).toEqual([`${SCRATCH}:3`]);
    expect(screen.getByTestId("file-link")).toHaveTextContent("the decisions");
    expect(screen.queryByRole("link")).toBeNull();
  });

  it("leaves protocol-relative web URLs as ordinary links", () => {
    render(<MarkdownRenderer content="[guide](//example.com/docs/guide.md)" />);
    expect(linkedPaths()).toEqual([]);
    expect(screen.getByRole("link", { name: "guide" })).toHaveAttribute("href", "//example.com/docs/guide.md");
  });

  it("leaves URLs, words with slashes and code blocks alone", () => {
    const { container } = render(
      <MarkdownRenderer
        content={"Visit https://example.com/docs/guide.md and/or TCP/IP.txt\n\n```\ncat /etc/hosts.conf\n```"}
      />,
    );
    expect(linkedPaths()).toEqual([]);
    expect(container.querySelector("a")?.getAttribute("href")).toBe("https://example.com/docs/guide.md");
  });
});

describe("filePathOfHref", () => {
  it("reads file URLs and absolute, home and ./ paths", () => {
    expect(filePathOfHref("file:///tmp/out.csv")?.path).toBe("/tmp/out.csv");
    expect(filePathOfHref("/tmp/a%20b.md")?.path).toBe("/tmp/a b.md");
    expect(filePathOfHref("~/notes/todo.md:4")).toMatchObject({ path: "~/notes/todo.md", line: 4 });
    expect(filePathOfHref("./src/app.tsx")?.path).toBe("./src/app.tsx");
  });

  it("leaves web links, anchors and app routes as links", () => {
    expect(filePathOfHref("https://example.com/a.md")).toBeNull();
    expect(filePathOfHref("//example.com/docs/guide.md")).toBeNull();
    expect(filePathOfHref("#section")).toBeNull();
    expect(filePathOfHref("/settings/billing")).toBeNull();
  });
});
