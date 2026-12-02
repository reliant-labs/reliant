import { render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { MarkdownRenderer } from "../MarkdownRenderer";

vi.mock("../FileLink", () => ({
  FileLink: ({ path }: { path: string }) => (
    <span data-testid="file-link">{path}</span>
  ),
}));

describe("MarkdownRenderer blockRemoteImages", () => {
  it("renders a remote markdown image as its alt text, never an <img>", () => {
    const { container } = render(
      <MarkdownRenderer content="![tracker](https://evil.example/p.png)" blockRemoteImages />,
    );
    expect(container.querySelector("img")).toBeNull();
    expect(screen.getByText("[image: tracker]")).toBeInTheDocument();
  });

  it("does not turn a bare image URL into an image", () => {
    const { container } = render(
      <MarkdownRenderer content="https://evil.example/p.png" blockRemoteImages />,
    );
    expect(container.querySelector("img")).toBeNull();
  });

  it("still loads remote images by default", () => {
    const { container } = render(
      <MarkdownRenderer content="![pic](https://example.com/p.png)" />,
    );
    expect(container.querySelector("img")).not.toBeNull();
  });
});
