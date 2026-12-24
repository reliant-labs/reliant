/**
 * A path outside every workspace (the chat's scratch directory, the home
 * directory) opens read-only on the chat's machine, so it is a live link. It
 * used to be drawn with the unopenable look — muted, `cursor-not-allowed` —
 * and read as dead.
 */
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { PathClassificationResult } from "../../../lib/fileOpener";
import { FileLink } from "../FileLink";

const mocks = vi.hoisted(() => ({
  open: vi.fn(),
  classification: null as unknown as PathClassificationResult,
}));

vi.mock("../../../lib/fileOpener", () => ({
  useFileOpener: () => mocks.open,
  usePathClassification: () => mocks.classification,
}));

const SCRATCH = "/home/workspace/.reliant/scratch/e0032190-5df1-5643-917c-4e000c1dca28/assistant/DECISIONS.md";

function classified(overrides: Partial<PathClassificationResult>): PathClassificationResult {
  return {
    classification: "external",
    targetWorktreeId: null,
    matchedWorktree: null,
    isClickable: true,
    tooltipMessage: "",
    ...overrides,
  };
}

describe("FileLink", () => {
  beforeEach(() => {
    mocks.open.mockClear();
  });

  it("draws a path outside the project as a live link and opens it", async () => {
    mocks.classification = classified({ classification: "external", isClickable: true });
    render(<FileLink path={`${SCRATCH}:7`} inline prose />);

    const link = screen.getByRole("button", { name: /DECISIONS\.md/ });
    expect(link).toHaveClass("text-primary-ink", "cursor-pointer");
    expect(link).not.toHaveClass("cursor-not-allowed");

    await userEvent.setup().click(link);
    expect(mocks.open).toHaveBeenCalledWith(expect.objectContaining({ path: SCRATCH, line: 7 }), undefined);
  });

  it("opens a ~ path as written; the server expands it on the chat's machine", async () => {
    mocks.classification = classified({ classification: "external", isClickable: true });
    render(<FileLink path="~/.reliant/scratch/c1/notes.md" inline prose />);

    await userEvent.setup().click(screen.getByRole("button"));
    expect(mocks.open).toHaveBeenCalledWith(
      expect.objectContaining({ path: "~/.reliant/scratch/c1/notes.md", isAbsolute: true }),
      undefined,
    );
  });

  it.each([
    "/tmp/my notes.md",
    "/Users/me/Application Support/settings.json",
    "~/my notes/todo.org",
  ])("opens an inline path containing spaces: %s", async (path) => {
    mocks.classification = classified({ classification: "external", isClickable: true });
    render(<FileLink path={`${path}:12:3`} inline prose />);

    await userEvent.setup().click(screen.getByRole("button"));
    expect(mocks.open).toHaveBeenCalledWith(
      expect.objectContaining({ path, line: 12, column: 3, isAbsolute: true }),
      undefined,
    );
  });

  it("opens a path inside the project in its workspace", async () => {
    mocks.classification = classified({ classification: "current", targetWorktreeId: "wt-1" });
    render(<FileLink path="/workspace/src/app.tsx" worktreeId="wt-1" inline />);

    const link = screen.getByRole("button");
    expect(link).toHaveClass("text-primary-ink");
    await userEvent.setup().click(link);
    expect(mocks.open).toHaveBeenCalledWith(expect.objectContaining({ path: "/workspace/src/app.tsx" }), "wt-1");
  });

  it("leaves only a path that cannot be opened as dead text", () => {
    mocks.classification = classified({ classification: "external", isClickable: false });
    const { container } = render(<FileLink path="./src/app.tsx" inline />);

    expect(screen.queryByRole("button")).toBeNull();
    expect(container.querySelector(".file-link")).toHaveClass("cursor-not-allowed");
  });
});
