import React, { useState } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { FilterMenu, FilterMultiMenu } from "./filter_toolbar";

const options = [
  { value: "a", label: "Alpha", count: 4 },
  { value: "b", label: "Beta" },
];
afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

function Example({ multi = false }: { multi?: boolean }) {
  const [value, setValue] = useState<string>();
  const [values, setValues] = useState<string[]>([]);
  return multi ? (
    <FilterMultiMenu label="Kind" values={values} options={options} onChange={setValues} />
  ) : (
    <FilterMenu label="Kind" value={value} options={options} onChange={setValue} />
  );
}

describe.each([false, true])("filter menu (multiple=%s)", (multi) => {
  it("opens at either end, navigates, chooses, and restores focus", async () => {
    const user = userEvent.setup();
    render(<Example multi={multi} />);
    const trigger = screen.getByRole("button", { name: "Kind" });
    const role = multi ? "menuitemcheckbox" : "menuitemradio";
    trigger.focus();
    await user.keyboard("{ArrowDown}");
    let items = screen.getAllByRole(role);
    expect(document.activeElement).toBe(items[0]);
    await user.keyboard("{ArrowDown}");
    expect(document.activeElement).toBe(items[1]);
    await user.keyboard("{End}");
    expect(document.activeElement).toBe(items.at(-1));
    await user.keyboard("{ArrowDown}");
    expect(document.activeElement).toBe(items[0]);
    await user.keyboard("{ArrowUp}");
    expect(document.activeElement).toBe(items.at(-1));
    await user.keyboard("{Home}");
    expect(document.activeElement).toBe(items[0]);
    await user.keyboard("{Escape}");
    expect(screen.queryByRole("menu")).toBeNull();
    expect(document.activeElement).toBe(trigger);
    await user.keyboard("{ArrowUp}");
    items = screen.getAllByRole(role);
    expect(document.activeElement).toBe(items.at(-1));
    await user.keyboard("{Enter}");
    expect(trigger.textContent).toContain("Beta");
    if (multi) {
      expect(screen.getByRole(role, { name: "Beta" }).getAttribute("aria-checked")).toBe("true");
      expect(document.activeElement).toBe(items.at(-1));
      await user.keyboard("{Escape}");
    }
    expect(screen.queryByRole("menu")).toBeNull();
    expect(document.activeElement).toBe(trigger);
  });

  it("contains long options in a capped scroll panel and can choose the last option", async () => {
    const user = userEvent.setup();
    const longOptions = Array.from({ length: 50 }, (_, index) => ({
      value: String(index),
      label: `Option ${index}`,
    }));
    const onChange = vi.fn();
    // jsdom has neither Tailwind nor layout. Supply the utility declarations and
    // capped measurement; overflow must be on the positioned panel, not a child.
    const { container } = render(
      <>
        <style>{".max-h-80 { max-height: 20rem; } .overflow-y-auto { overflow-y: auto; }"}</style>
        {multi ? (
          <FilterMultiMenu label="Kind" values={[]} options={longOptions} onChange={onChange} />
        ) : (
          <FilterMenu label="Kind" options={longOptions} onChange={onChange} />
        )}
      </>,
    );
    vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (
      this: HTMLElement,
    ) {
      const height = this.getAttribute("role") === "menu" ? 320 : 32;
      const top = this.getAttribute("role") === "menu" ? 0 : window.innerHeight - 40;
      return {
        x: 20,
        y: top,
        top,
        bottom: top + height,
        left: 20,
        right: 220,
        width: 200,
        height,
        toJSON() {},
      };
    });
    await user.click(screen.getByRole("button", { name: "Kind" }));
    const menu = screen.getByRole("menu");
    expect(container.contains(menu)).toBe(false);
    // These properties together keep excess options inside the measured panel
    // while allowing the browser to scroll focused options into view.
    expect(getComputedStyle(menu).maxHeight).toBe("20rem");
    expect(getComputedStyle(menu).overflowY).toBe("auto");
    await waitFor(() => expect(Number.parseFloat(menu.style.top)).toBe(window.innerHeight - 364));
    expect(Number.parseFloat(menu.style.top)).toBeGreaterThanOrEqual(8);
    expect(Number.parseFloat(menu.style.top) + 320).toBeLessThan(window.innerHeight);
    const items = screen.getAllByRole(multi ? "menuitemcheckbox" : "menuitemradio");
    expect(items.length).toBe(multi ? 50 : 51);
    await user.keyboard("{End}");
    expect(document.activeElement).toBe(items.at(-1));
    await user.keyboard("{Enter}");
    expect(onChange).toHaveBeenCalledWith(multi ? ["49"] : "49");
  });

  it("portals out of a clipping ancestor and flips above a bottom-edge trigger", async () => {
    const user = userEvent.setup();
    // jsdom has no layout: supply the measured rectangles used by Popover.
    vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (
      this: HTMLElement,
    ) {
      const top = this.getAttribute("role") === "menu" ? 0 : window.innerHeight - 40;
      const height = this.getAttribute("role") === "menu" ? 200 : 32;
      return {
        x: 20,
        y: top,
        top,
        bottom: top + height,
        left: 20,
        right: 220,
        width: 200,
        height,
        toJSON() {},
      };
    });
    const { container } = render(
      <div style={{ overflow: "hidden", height: 32 }}>
        <Example multi={multi} />
      </div>,
    );
    const trigger = screen.getByRole("button", { name: "Kind" });
    await user.click(trigger);
    const menu = screen.getByRole("menu");
    expect(container.contains(menu)).toBe(false);
    expect(menu.parentElement).toBe(document.body);
    expect(menu.classList.contains("fixed")).toBe(true);
    await waitFor(() => expect(Number.parseFloat(menu.style.top)).toBe(window.innerHeight - 244));
    expect(Number.parseFloat(menu.style.top)).toBeGreaterThanOrEqual(8);
    await user.keyboard("{ArrowDown}");
    expect(document.activeElement).toBe(
      screen.getAllByRole(multi ? "menuitemcheckbox" : "menuitemradio")[0],
    );
    await user.keyboard("{Escape}");
    expect(document.activeElement).toBe(trigger);
  });
});

it("keeps a controlled value visible and clearable when its option disappears", async () => {
  const user = userEvent.setup();
  const onChange = vi.fn();
  const { rerender } = render(
    <FilterMenu label="Kind" value="a" options={options} onChange={onChange} />,
  );
  expect(screen.getByRole("button", { name: "Kind: Alpha" })).toBeTruthy();
  rerender(<FilterMenu label="Kind" value="a" options={[]} onChange={onChange} />);
  const trigger = screen.getByRole("button", { name: "Kind: a" });
  expect(trigger.className).toContain("bg-accent-surface");
  await user.click(screen.getByRole("button", { name: "Clear kind filter" }));
  expect(onChange).toHaveBeenCalledWith(undefined);
});
