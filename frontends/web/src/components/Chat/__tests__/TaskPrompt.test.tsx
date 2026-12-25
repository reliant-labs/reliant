/**
 * The to-do form (ask_user task: true): each item is marked Done or Not done,
 * with an optional note on why not, and sent in the ask_user answers shape.
 */

import { describe, expect, it, vi } from "vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { TaskPrompt } from "../TaskPrompt";

describe("TaskPrompt, one item", () => {
  it("sends Done at once on Mark done", async () => {
    const onSubmit = vi.fn();
    const user = userEvent.setup();
    render(<TaskPrompt tasks={["Run `gcloud auth login`"]} onSubmit={onSubmit} />);

    // The to-do is Markdown: its command is code.
    expect(screen.getByText("gcloud auth login").tagName).toBe("CODE");
    await user.click(screen.getByRole("button", { name: "Mark done" }));

    expect(onSubmit).toHaveBeenCalledTimes(1);
    expect(onSubmit).toHaveBeenCalledWith({
      answers: [{ question: "Run `gcloud auth login`", selected: ["Done"] }],
    });
    // Locked once sent: a second click sends nothing.
    expect(screen.getByRole("button", { name: /Sending/ })).toBeDisabled();
  });

  it("sends Not done with the note, from the note's Send", async () => {
    const onSubmit = vi.fn();
    const user = userEvent.setup();
    render(<TaskPrompt tasks={["Approve the deploy"]} onSubmit={onSubmit} />);

    await user.click(screen.getByRole("button", { name: "Not done" }));
    const note = screen.getByLabelText("Why not? (optional)");
    expect(note).toHaveFocus();
    await user.type(note, "I have no access");
    await user.click(screen.getByRole("button", { name: "Send" }));

    expect(onSubmit).toHaveBeenCalledWith({
      answers: [{ question: "Approve the deploy", selected: ["Not done"], freetext: "I have no access" }],
    });
  });

  it("sends Not done without a note, and Enter in the note sends it", async () => {
    const onSubmit = vi.fn();
    const user = userEvent.setup();
    render(<TaskPrompt tasks={["Approve the deploy"]} onSubmit={onSubmit} />);

    await user.click(screen.getByRole("button", { name: "Not done" }));
    await user.keyboard("{Enter}");

    expect(onSubmit).toHaveBeenCalledWith({
      answers: [{ question: "Approve the deploy", selected: ["Not done"] }],
    });
  });

  it("goes back from the note to Mark done", async () => {
    const onSubmit = vi.fn();
    const user = userEvent.setup();
    render(<TaskPrompt tasks={["Approve the deploy"]} onSubmit={onSubmit} />);

    await user.click(screen.getByRole("button", { name: "Not done" }));
    await user.click(screen.getByRole("button", { name: "Back" }));
    expect(screen.queryByLabelText("Why not? (optional)")).toBeNull();
    await user.click(screen.getByRole("button", { name: "Mark done" }));
    expect(onSubmit).toHaveBeenCalledWith({ answers: [{ question: "Approve the deploy", selected: ["Done"] }] });
  });
});

describe("TaskPrompt, several items", () => {
  const tasks = ["Sign in", "Approve the PR", "Rotate the key"];
  // The item shown: its marks are a group named after it.
  const shown = () => screen.getByRole("group");
  const markShown = (user: ReturnType<typeof userEvent.setup>, name: "Done" | "Not done") =>
    user.click(within(shown()).getByRole("button", { name }));

  it("shows one item at a time, with Back and Next between them", async () => {
    const user = userEvent.setup();
    render(<TaskPrompt tasks={tasks} onSubmit={vi.fn()} />);

    expect(screen.getByRole("group", { name: "Sign in" })).toBeInTheDocument();
    expect(screen.queryByText("Approve the PR")).toBeNull();
    expect(screen.getByTestId("task-prompt-steps")).toHaveTextContent("1 / 3");
    expect(screen.queryByRole("button", { name: "Back" })).toBeNull();

    await user.click(screen.getByRole("button", { name: "Next" }));
    expect(screen.getByRole("group", { name: "Approve the PR" })).toBeInTheDocument();
    expect(screen.getByTestId("task-prompt-steps")).toHaveTextContent("2 / 3");

    await user.click(screen.getByRole("button", { name: "Next" }));
    expect(screen.getByRole("group", { name: "Rotate the key" })).toBeInTheDocument();
    // The last item has no Next.
    expect(screen.queryByRole("button", { name: "Next" })).toBeNull();

    await user.click(screen.getByRole("button", { name: "Back" }));
    await user.click(screen.getByRole("button", { name: "Back" }));
    expect(screen.getByRole("group", { name: "Sign in" })).toBeInTheDocument();
  });

  it("marks each item, moving on after Done, keeps notes, and sends all once all are marked", async () => {
    const onSubmit = vi.fn();
    const user = userEvent.setup();
    render(<TaskPrompt tasks={tasks} onSubmit={onSubmit} />);

    const submit = screen.getByRole("button", { name: "Submit" });
    expect(submit).toBeDisabled();
    expect(screen.getByText("0 of 3 marked")).toBeInTheDocument();

    // Done on the first moves on to the second by itself.
    await markShown(user, "Done");
    expect(screen.getByRole("group", { name: "Approve the PR" })).toBeInTheDocument();
    expect(screen.getByText("1 of 3 marked")).toBeInTheDocument();
    expect(submit).toBeDisabled();
    expect(onSubmit).not.toHaveBeenCalled();

    // Not done stays, for the note.
    await markShown(user, "Not done");
    expect(screen.getByRole("group", { name: "Approve the PR" })).toBeInTheDocument();
    const note = screen.getByLabelText("Why not? (optional)");
    expect(note).toHaveFocus();
    await user.type(note, "CI is red");
    expect(screen.getByText("2 of 3 marked")).toBeInTheDocument();
    expect(submit).toBeDisabled();

    // Away and back: the mark and the note are kept.
    await user.click(screen.getByRole("button", { name: "Back" }));
    expect(within(shown()).getByRole("button", { name: "Done" })).toHaveAttribute("aria-pressed", "true");
    await user.click(screen.getByRole("button", { name: "Next" }));
    expect(within(shown()).getByRole("button", { name: "Not done" })).toHaveAttribute("aria-pressed", "true");
    expect(screen.getByLabelText("Why not? (optional)")).toHaveValue("CI is red");

    // Enter in the note moves on to the item still to mark.
    await user.click(screen.getByLabelText("Why not? (optional)"));
    await user.keyboard("{Enter}");
    expect(screen.getByRole("group", { name: "Rotate the key" })).toBeInTheDocument();
    expect(onSubmit).not.toHaveBeenCalled();

    await markShown(user, "Done");
    expect(screen.getByText("3 of 3 marked")).toBeInTheDocument();
    // Nothing left to mark: Done stays where it is, and Submit is enabled.
    expect(screen.getByRole("group", { name: "Rotate the key" })).toBeInTheDocument();
    expect(submit).toBeEnabled();
    expect(onSubmit).not.toHaveBeenCalled();
    await user.click(submit);

    expect(onSubmit).toHaveBeenCalledTimes(1);
    expect(onSubmit).toHaveBeenCalledWith({
      answers: [
        { question: "Sign in", selected: ["Done"] },
        { question: "Approve the PR", selected: ["Not done"], freetext: "CI is red" },
        { question: "Rotate the key", selected: ["Done"] },
      ],
    });
    expect(screen.getByRole("button", { name: /Sending/ })).toBeDisabled();
  });

  it("moves on from Done to an unmarked item before it, skipping marked ones", async () => {
    const user = userEvent.setup();
    render(<TaskPrompt tasks={tasks} onSubmit={vi.fn()} />);

    // Mark the last two first, then the first: nothing is left after it.
    await user.click(screen.getByRole("button", { name: "Next" }));
    await markShown(user, "Done");
    expect(screen.getByRole("group", { name: "Rotate the key" })).toBeInTheDocument();
    await markShown(user, "Done");
    // Wraps around to the one item still to mark.
    expect(screen.getByRole("group", { name: "Sign in" })).toBeInTheDocument();
  });

  it("sends a note only with Not done, the mark it was typed under", async () => {
    const onSubmit = vi.fn();
    const user = userEvent.setup();
    render(<TaskPrompt tasks={tasks.slice(0, 2)} onSubmit={onSubmit} />);

    await markShown(user, "Not done");
    await user.type(screen.getByLabelText("Why not? (optional)"), "later");
    // Changed to Done: the note is hidden, and not sent.
    await markShown(user, "Done");
    await markShown(user, "Done");
    await user.click(screen.getByRole("button", { name: "Submit" }));

    expect(onSubmit).toHaveBeenCalledWith({
      answers: [
        { question: "Sign in", selected: ["Done"] },
        { question: "Approve the PR", selected: ["Done"] },
      ],
    });
  });
});
