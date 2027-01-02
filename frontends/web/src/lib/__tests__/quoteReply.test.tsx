import { cleanup, render } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { LONG_CODE_BLOCK_LINES } from "../../components/Chat/CodeBlock";
import { MarkdownRenderer } from "../../components/Chat/MarkdownRenderer";
import { MessageQuote } from "../../components/Chat/MessageQuote";
import { markdownOfSlice, quotableSelection, quoteMarkdown, quoteSource, splitQuotes, withQuote } from "../quoteReply";

vi.mock("../open-link", () => ({ openLink: vi.fn() }));

afterEach(() => {
  window.getSelection()?.removeAllRanges();
  cleanup();
});

/** The text node holding `text`, and where in it `text` starts. */
function find(root: Element, text: string): [Text, number] {
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
  while (walker.nextNode()) {
    const node = walker.currentNode as Text;
    const at = node.data.indexOf(text);
    if (at >= 0) return [node, at];
  }
  throw new Error(`no text node with ${text}`);
}

function select(root: Element, from: string, to: string) {
  const [startNode, start] = find(root, from);
  const [endNode, end] = find(root, to);
  window.getSelection()?.setBaseAndExtent(startNode, start, endNode, end + to.length);
}

function answer(content: string, id = "m1") {
  return (
    <div {...quoteSource("chat-1", id)} data-testid={id}>
      <MarkdownRenderer content={content} />
    </div>
  );
}

function quoted(content: string, from: string, to: string): string | undefined {
  const { container } = render(answer(content));
  select(container, from, to);
  return quotableSelection()?.markdown;
}

describe("withQuote", () => {
  it("puts the quote below what is typed, with an empty line to go on in", () => {
    expect(withQuote("Typed so far", "one\n\ntwo")).toBe("Typed so far\n\n> one\n>\n> two\n\n");
    expect(withQuote("", "one")).toBe("> one\n\n");
    expect(withQuote("> one\n\n", "two")).toBe("> one\n\n> two\n\n");
  });

  it("quotes a file reference as code", () => {
    expect(quoteMarkdown("see [[src/a.ts:1-20]]")).toBe("> see `src/a.ts:1-20`");
  });
});

describe("quotableSelection", () => {
  it("reads part of a paragraph, with its marks", () => {
    expect(quoted("Read **the whole** file with `cat` first.", "whole", "cat")).toBe("**whole** file with `cat`");
  });

  it("keeps paragraphs apart", () => {
    expect(quoted("First one.\n\nSecond one.\n\nThird one.", "one.", "Second")).toBe("one.\n\nSecond");
  });

  it("quotes part of a code block as code with its language, without the block's header", () => {
    expect(quoted("Before\n\n```python\nfirst = 1\nsecond = 2\n```\n\nAfter", "second", "2")).toBe("```python\nsecond = 2\n```");
    cleanup();
    expect(quoted("Before\n\n```python\nfirst = 1\n```\n\nAfter", "Before", "After")).toBe(
      "Before\n\n```python\nfirst = 1\n```\n\nAfter",
    );
  });

  it("quotes a long code block without its Show all button", () => {
    const lines = Array.from({ length: LONG_CODE_BLOCK_LINES + 1 }, (_, i) => `line ${i}`).join("\n");
    const message = `Before\n\n\`\`\`python\n${lines}\n\`\`\`\n\nAfter`;
    const { container, getByRole } = render(answer(message));
    expect(getByRole("button", { name: /^Show all/ })).toBeTruthy();
    select(container, "Before", "After");
    expect(quotableSelection()?.markdown).toBe(message);
  });

  it("keeps lists, and takes part of one item as a phrase", () => {
    const list = "1. alpha one\n2. beta two\n   - nested three\n3. gamma four";
    expect(quoted(list, "beta", "four")).toBe("2. beta two\n   - nested three\n3. gamma four");
    cleanup();
    expect(quoted(list, "two", "two")).toBe("two");
  });

  it("takes whole table rows under their header, and one cell as a phrase", () => {
    const table = "| Name | Size |\n| --- | --- |\n| a | 1 |\n| bee | 22 |";
    expect(quoted(table, "bee", "22")).toBe("| Name | Size |\n| --- | --- |\n| bee | 22 |");
    cleanup();
    expect(quoted(table, "bee", "bee")).toBe("bee");
  });

  it("keeps links and quotes", () => {
    expect(quoted("> See [the docs](https://example.com/a).", "See", "docs")).toBe("> See [the docs](https://example.com/a)");
  });

  it("takes a selection that only reaches the start of the next message as one message's", () => {
    const { container } = render(
      <>
        {answer("The first answer.", "m1")}
        {answer("The second answer.", "m2")}
      </>,
    );
    const [start] = find(container, "The first");
    const [end] = find(container, "The second");
    window.getSelection()?.setBaseAndExtent(start, 0, end, 0);
    expect(quotableSelection()).toMatchObject({ chatId: "chat-1", messageId: "m1", markdown: "The first answer." });
  });

  it("is null for the words of two messages, and for text that is no message's", () => {
    const { container } = render(
      <>
        {answer("The first answer.", "m1")}
        <p>A tool row</p>
        {answer("The second answer.", "m2")}
      </>,
    );
    select(container, "first", "second");
    expect(quotableSelection()).toBeNull();
    select(container, "tool", "row");
    expect(quotableSelection()).toBeNull();
  });

  it("leaves a selection alone while the cursor is in a text field", () => {
    const { container } = render(
      <>
        {answer("The first answer.")}
        <textarea />
      </>,
    );
    container.querySelector("textarea")!.focus();
    select(container, "first", "answer");
    expect(quotableSelection()).toBeNull();
  });

  it("keeps the line breaks of a message shown as typed", () => {
    const { container } = render(<div {...quoteSource("chat-1", "m1", true)}>{"one\n  two\nthree"}</div>);
    window.getSelection()?.selectAllChildren(container.firstElementChild!);
    expect(quotableSelection()?.markdown).toBe("one\n  two\nthree");
  });
});

describe("markdownOfSlice", () => {
  const source = "Before\n```go\na := 1\nb := 2\n```\nAfter";
  const slice = (from: string, to: string) => markdownOfSlice(source, source.indexOf(from), source.indexOf(to) + to.length);

  it("gives part of a code block its fences", () => {
    expect(slice("b :=", "2")).toBe("```go\nb := 2\n```");
    expect(slice("Before", "a := 1")).toBe("Before\n```go\na := 1\n```");
    expect(slice("b := 2", "After")).toBe("```go\nb := 2\n```\nAfter");
  });

  it("leaves the rest as it is", () => {
    expect(slice("After", "After")).toBe("After");
    expect(markdownOfSlice(source, 0, source.length)).toBe(source);
  });
});

describe("splitQuotes", () => {
  it("splits what was quoted from what was typed", () => {
    expect(splitQuotes("Hello\n\n> one\n>\n> two\n\nYes.")).toEqual([
      { quote: false, text: "Hello" },
      { quote: true, text: "> one\n>\n> two" },
      { quote: false, text: "Yes." },
    ]);
  });

  it("takes a > inside a fenced code block as code", () => {
    const text = "Run\n```sh\n> prompt\n```\ndone";
    expect(splitQuotes(text)).toEqual([{ quote: false, text }]);
  });

  it("leaves a message without a quote exactly as typed", () => {
    expect(splitQuotes("\n  a > b\n\n")).toEqual([{ quote: false, text: "\n  a > b\n\n" }]);
  });
});

describe("MessageQuote", () => {
  it("draws code as code, and neither raw HTML nor an image", () => {
    const { container } = render(
      <MessageQuote text={"> Look <b>here</b> ![x](https://example.com/x.png)\n>\n> ```go\n> a := 1\n> ```"} />,
    );
    expect(container.querySelector("blockquote pre code")).toHaveTextContent("a := 1");
    expect(container.querySelector("img, b")).toBeNull();
  });
});
