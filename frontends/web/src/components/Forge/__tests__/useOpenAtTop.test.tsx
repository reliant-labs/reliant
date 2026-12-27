// Copyright (c) 2026 Reliant Labs

import { afterEach, expect, it, vi } from "vitest";
import { render, screen } from "@testing-library/react";

import Modal from "@/components/forge-ui/modal";

import { useOpenAtTop } from "../useOpenAtTop";

const original = Element.prototype.scrollIntoView;
afterEach(() => {
  Element.prototype.scrollIntoView = original;
});

function Dialog({ open }: { open: boolean }) {
  const content = useOpenAtTop(open);
  return (
    <Modal open={open} onClose={() => {}} title="Delete prod?">
      <div ref={content} data-testid="content">
        <input data-testid="confirm" />
      </div>
    </Modal>
  );
}

it("scrolls to the top of the content after the dialog focused its first control, and keeps that focus", () => {
  const scrolled: { from: Element; focus: Element | null }[] = [];
  Element.prototype.scrollIntoView = vi.fn(function (this: Element) {
    scrolled.push({ from: this, focus: document.activeElement });
  });
  const view = render(<Dialog open={false} />);
  expect(scrolled).toEqual([]);

  view.rerender(<Dialog open />);
  expect(scrolled).toEqual([{ from: screen.getByTestId("content"), focus: screen.getByTestId("confirm") }]);
  expect(document.activeElement).toBe(screen.getByTestId("confirm"));

  // Once per opening: a later render must not move what the person scrolled to.
  view.rerender(<Dialog open />);
  expect(scrolled).toHaveLength(1);
});
