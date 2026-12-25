/**
 * An ask_user question is Markdown an agent wrote: the question text and each
 * option's description render as Markdown, an option's label as inline
 * Markdown only, and a link inside an option opens without selecting it.
 */
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { QuestionPrompt, type QuestionItem } from "../QuestionPrompt";
import { TaskPrompt } from "../TaskPrompt";

const openLink = vi.fn();
vi.mock("../../../lib/open-link", () => ({
  openLink: (url: string, worktreeId?: string) => openLink(url, worktreeId),
}));

const question: QuestionItem = {
  question: "Merge **PR 7** now?\n\n- CI is `green`\n- one review\n\n<script>alert(1)</script>",
  options: [
    { label: "**Yes** (Recommended)", description: "I merge it:\n\n1. squash\n2. delete the branch" },
    { label: "- Wait for [the review](https://example.com/review)", description: "" },
  ],
  allowMultiple: false,
};

describe("QuestionPrompt Markdown", () => {
  it("renders the question text as Markdown, without raw HTML", () => {
    const { container } = render(<QuestionPrompt questions={[question]} onSubmit={vi.fn()} />);
    expect(screen.getByText("PR 7").tagName).toBe("STRONG");
    expect(screen.getByText("green").tagName).toBe("CODE");
    expect(screen.getByText("one review").tagName).toBe("LI");
    expect(container.querySelector("script")).toBeNull();
    expect(container.textContent).not.toContain("alert(1)");
  });

  it("renders an option's label as inline Markdown and its description as Markdown", () => {
    render(<QuestionPrompt questions={[question]} onSubmit={vi.fn()} />);
    const [yes, wait] = screen.getAllByRole("radio");
    expect(screen.getByText("Yes").tagName).toBe("STRONG");
    // The description's list is a list.
    expect(yes!.querySelectorAll("ol li")).toHaveLength(2);
    // The label's "- " is no list: the label stays one line.
    expect(wait!.querySelector("ul, li")).toBeNull();
    expect(wait).toHaveTextContent("- Wait for the review");
  });

  it("opens a Markdown link in a label without selecting its option", async () => {
    const user = userEvent.setup();
    render(<QuestionPrompt questions={[question]} onSubmit={vi.fn()} />);
    const wait = screen.getAllByRole("radio")[1]!;
    await user.click(screen.getByRole("link", { name: "the review" }));
    expect(openLink).toHaveBeenCalledWith("https://example.com/review", undefined);
    expect(wait).toHaveAttribute("aria-checked", "false");
  });
});

describe("TaskPrompt Markdown", () => {
  it("renders a to-do's text as Markdown, its group still named by it", async () => {
    const user = userEvent.setup();
    render(<TaskPrompt tasks={["Run `gcloud auth login`", "Approve **the PR**"]} onSubmit={vi.fn()} />);
    expect(screen.getByText("gcloud auth login").tagName).toBe("CODE");
    await user.click(screen.getByRole("button", { name: "Next" }));
    expect(screen.getByText("the PR").tagName).toBe("STRONG");
    expect(screen.getByRole("group", { name: "Approve the PR" })).toBeInTheDocument();
  });
});
