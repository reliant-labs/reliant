/**
 * SafeMarkdown: an agent's Markdown (a question, a notice) as React elements,
 * never raw HTML, with only http(s)/mailto links, no images loaded, and an
 * inline variant that keeps a label or a row summary to one line.
 */
import { fireEvent, render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";
import { SafeMarkdown } from "../SafeMarkdown";

const openLink = vi.fn();
vi.mock("../../../lib/open-link", () => ({
  openLink: (url: string, worktreeId?: string) => openLink(url, worktreeId),
}));

beforeEach(() => openLink.mockClear());

function renderMd(text: string, inline = false) {
  return render(
    <div data-testid="md">
      <SafeMarkdown text={text} inline={inline} />
    </div>,
  ).getByTestId("md");
}

describe("SafeMarkdown block", () => {
  it("renders bold, lists, code and headings", () => {
    const md = renderMd("Pick **one**:\n\n- `alpha`\n- beta\n\n```\ngo test\n```\n\n## Why");
    expect(screen.getByText("one").tagName).toBe("STRONG");
    expect(md.querySelectorAll("li")).toHaveLength(2);
    expect(screen.getByText("alpha").tagName).toBe("CODE");
    expect(md.querySelector("pre")).toHaveTextContent("go test");
    // A heading is a bold line, not a page heading.
    expect(screen.queryByRole("heading")).toBeNull();
    expect(screen.getByText("Why")).toHaveClass("font-semibold");
  });

  it("drops raw HTML and loads no image", () => {
    const md = renderMd('Hi <b>there</b>\n\n<script>alert(1)</script>\n\n![chart](https://evil.example/x.png)');
    expect(md.querySelector("script")).toBeNull();
    expect(md.querySelector("b")).toBeNull();
    expect(md.textContent).not.toContain("alert(1)");
    expect(md.querySelector("img")).toBeNull();
    expect(md).toHaveTextContent("[image: chart]");
  });

  it("links bare URLs and http(s) links, and leaves any other target as text", () => {
    const md = renderMd("See https://example.com/a and [docs](https://example.com/docs). [bad](javascript:alert(1)) [rel](/settings)");
    const hrefs = screen.getAllByRole("link").map((a) => a.getAttribute("href"));
    // The javascript: and relative links are their text alone.
    expect(hrefs).toEqual(["https://example.com/a", "https://example.com/docs"]);
    expect(md).toHaveTextContent("bad rel");
    for (const link of screen.getAllByRole("link")) {
      expect(link).toHaveAttribute("target", "_blank");
      expect(link).toHaveAttribute("rel", "noopener noreferrer");
      expect(link).toHaveClass("text-primary-ink", "underline");
    }
  });

  it("opens a link through openLink and does not let the click reach its container", () => {
    const outer = vi.fn();
    render(
      <div onClick={outer}>
        <SafeMarkdown text="[docs](https://example.com/docs)" worktreeId="wt-1" />
      </div>,
    );
    fireEvent.click(screen.getByRole("link", { name: "docs" }));
    expect(openLink).toHaveBeenCalledWith("https://example.com/docs", "wt-1");
    expect(outer).not.toHaveBeenCalled();
  });
});

describe("SafeMarkdown inline", () => {
  it("renders bold, italics, code and links, with no block element", () => {
    const md = renderMd("**Yes**, use _the_ `main` [branch](https://example.com/b)", true);
    expect(screen.getByText("Yes").tagName).toBe("STRONG");
    expect(screen.getByText("the").tagName).toBe("EM");
    expect(screen.getByText("main").tagName).toBe("CODE");
    expect(screen.getByRole("link", { name: "branch" })).toHaveAttribute("href", "https://example.com/b");
    expect(md.querySelector("p, div, ul, ol, li, pre, blockquote, h1, h2, table")).toBeNull();
  });

  it("keeps block syntax as typed and folds lines into one", () => {
    const md = renderMd("1. Yes\n# Title\n- item\n> quote\n\nnext paragraph", true);
    expect(md.querySelector("p, ol, ul, li, h1, blockquote, br")).toBeNull();
    expect(md.textContent).toContain("1. Yes");
    expect(md.textContent).toContain("# Title");
    expect(md.textContent).toContain("- item");
    expect(md.textContent).toContain("> quote");
    expect(md.textContent).not.toContain("\n\n");
  });

  it("drops raw HTML tags, keeping the text between them as text", () => {
    const md = renderMd("Merge <img src=x onerror=alert(1)><script>alert(2)</script> <b>now</b>?", true);
    expect(md.querySelector("img, script, b")).toBeNull();
    expect(md).toHaveTextContent("Merge alert(2) now?");
  });
});
