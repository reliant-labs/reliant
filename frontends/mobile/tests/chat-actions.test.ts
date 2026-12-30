import { describe, expect, it } from "@jest/globals";
import { chatWebOrigin, chatWebUrl } from "../src/lib/chat-action-link";
import { completeAnswers, parseQuestion } from "../src/lib/chat-action-questions";

describe("browser handoff", () => {
  it("defaults to the first-party web origin only for hosted auth at the pinned API", () => {
    expect(chatWebOrigin(undefined, "https://api.reliantapi.com/", true)).toBe(
      "https://app.reliantlabs.io",
    );
    expect(chatWebOrigin(undefined, "https://api.reliantapi.com", false)).toBeUndefined();
    expect(chatWebOrigin(undefined, "https://self-hosted.example", true)).toBeUndefined();
    expect(chatWebOrigin("http://localhost:3000", "http://localhost:8080", false)).toBe(
      "http://localhost:3000",
    );
  });

  it("uses only an allowed origin and escapes the chat id", () => {
    expect(chatWebUrl("https://reliant.example", "chat/1")).toBe(
      "https://reliant.example/m/chats/chat%2F1",
    );
    expect(chatWebUrl("http://localhost:3000", "c")).toBe("http://localhost:3000/m/chats/c");
    for (const url of [
      undefined,
      "http://example.com",
      "https://user:pass@example.com",
      "https://example.com/path",
      "https://example.com/?token=x",
      "javascript:alert(1)",
    ]) {
      expect(chatWebUrl(url, "c")).toBeUndefined();
    }
  });
});

describe("question metadata", () => {
  it("supports multiple questions, old envelope and double encoding", () => {
    const metadata = JSON.stringify({
      type: "ask_user",
      input: JSON.stringify({
        questions: JSON.stringify([
          {
            question: "Pick",
            options: [{ label: "A", description: "First" }],
            allow_multiple: true,
          },
          { question: "Why" },
        ]),
      }),
    });
    const form = parseQuestion(metadata)!;
    expect(form.items).toEqual([
      { question: "Pick", options: [{ label: "A", description: "First" }], allowMultiple: true },
      { question: "Why", options: [], allowMultiple: false },
    ]);
    expect(
      completeAnswers(form, [
        { question: "Pick", selected: ["A"] },
        { question: "Why", selected: [], freetext: "because" },
      ]),
    ).toBe(true);
    expect(
      completeAnswers(form, [
        { question: "Pick", selected: ["A"] },
        { question: "Why", selected: [] },
      ]),
    ).toBe(false);
  });
  it("requires explicit done or not done for every task", () => {
    const form = parseQuestion(
      JSON.stringify({ type: "ask_user", task: true, questions: [{ question: "Do it" }] }),
    )!;
    expect(completeAnswers(form, [{ question: "Do it", selected: [], freetext: "note" }])).toBe(
      false,
    );
    expect(
      completeAnswers(form, [{ question: "Do it", selected: ["Not done"], freetext: "note" }]),
    ).toBe(true);
  });
  it("does not offer an incomplete or unrecognized question for submission", () => {
    expect(parseQuestion("bad")).toBeNull();
    expect(
      parseQuestion(JSON.stringify({ type: "ask_user", questions: [{ question: "x" }, {}] })),
    ).toBeNull();
    expect(
      parseQuestion(JSON.stringify({ type: "other", questions: [{ question: "x" }] })),
    ).toBeNull();
  });
});
