import { readFileSync } from "node:fs";
import { resolve } from "node:path";
import { afterEach, describe, expect, it, vi } from "vitest";
import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { MobileInstallMenuItem } from "../MobileInstallMenuItem";

const ANDROID = "Mozilla/5.0 (Linux; Android 16; Pixel 10) AppleWebKit/537.36 Chrome/143.0.0.0 Mobile Safari/537.36";
const row = () => screen.getByRole("button", { name: "Add to Home Screen" });

/** Chromium's offer to install, as the page hears it. */
function offerInstall(prompt: () => Promise<unknown>) {
  const event = Object.assign(new Event("beforeinstallprompt", { cancelable: true }), { prompt });
  act(() => void window.dispatchEvent(event));
  return event;
}

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

describe("MobileInstallMenuItem", () => {
  it("opens the steps in a dialog of their own, and gives focus back to the row", async () => {
    const user = userEvent.setup();
    const { container } = render(<MobileInstallMenuItem />);
    const before = container.innerHTML;
    await user.click(row());

    const dialog = await screen.findByRole("dialog", { name: "Add to Home Screen" });
    // Nothing grows inside the nav: that is what squashed its rows into each other.
    expect(container.contains(dialog)).toBe(false);
    expect(container.children).toHaveLength(1);
    expect(within(dialog).getAllByRole("listitem")).toHaveLength(3);
    // Focus starts on the steps, not the link under them, which would scroll step 1 away on a short screen.
    expect(within(dialog).getByRole("list")).toHaveFocus();

    await user.click(within(dialog).getByRole("button", { name: "Close dialog" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(container.innerHTML).toBe(before);
    expect(row()).toHaveFocus();
  });

  it("returns focus to the install row when a Safari tap leaves another drawer control focused", async () => {
    const user = userEvent.setup();
    render(<><button>Another drawer control</button><MobileInstallMenuItem /></>);
    const otherControl = screen.getByRole("button", { name: "Another drawer control" });
    otherControl.focus();

    // Unlike userEvent.click, Safari's button click does not move focus.
    fireEvent.click(row());
    expect(otherControl).toHaveFocus();
    const dialog = await screen.findByRole("dialog", { name: "Add to Home Screen" });
    expect(within(dialog).getByRole("list")).toHaveFocus();

    await user.click(within(dialog).getByRole("button", { name: "Close dialog" }));
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();
    expect(row()).toHaveFocus();
  });

  it("shows this phone's steps only, with the other platform's one tap away", async () => {
    const user = userEvent.setup();
    vi.spyOn(navigator, "userAgent", "get").mockReturnValue(ANDROID);
    render(<MobileInstallMenuItem />);
    await user.click(row());
    expect(await screen.findByRole("list", { name: "Steps for Android" })).toHaveTextContent("Open Chrome's menu");
    expect(screen.queryByText("Tap Share")).not.toBeInTheDocument();

    await user.click(screen.getByRole("button", { name: "Show steps for iPhone and iPad" }));
    expect(screen.getByRole("list", { name: "Steps for iPhone and iPad" })).toHaveTextContent("Tap Share");
    expect(screen.queryByText("Open Chrome's menu")).not.toBeInTheDocument();
  });

  it("opens the browser's own install dialog when it offers one, and the steps once that is spent", async () => {
    const user = userEvent.setup();
    render(<MobileInstallMenuItem />);
    const prompt = vi.fn().mockResolvedValue({ outcome: "dismissed" });
    expect(offerInstall(prompt).defaultPrevented).toBe(true);

    await user.click(row());
    expect(prompt).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole("dialog")).not.toBeInTheDocument();

    await user.click(row());
    expect(await screen.findByRole("dialog", { name: "Add to Home Screen" })).toBeInTheDocument();
    expect(prompt).toHaveBeenCalledTimes(1);
  });

  it("shows the steps when the browser refuses to open its dialog", async () => {
    const user = userEvent.setup();
    render(<MobileInstallMenuItem />);
    offerInstall(() => Promise.reject(new Error("NotAllowedError")));
    await user.click(row());
    expect(await screen.findByRole("dialog", { name: "Add to Home Screen" })).toBeInTheDocument();
  });

  it("is gone when Reliant runs from the home screen", () => {
    vi.stubGlobal("matchMedia", (query: string) => ({
      matches: query === "(display-mode: standalone)",
      addEventListener() {},
      removeEventListener() {},
    }));
    const { container } = render(<MobileInstallMenuItem />);
    expect(container).toBeEmptyDOMElement();
  });

  it("goes once the app is installed, and returns if the browser offers it again", async () => {
    render(<MobileInstallMenuItem />);
    act(() => void window.dispatchEvent(new Event("appinstalled")));
    await waitFor(() => expect(screen.queryByRole("button")).not.toBeInTheDocument());
    offerInstall(vi.fn());
    expect(row()).toBeInTheDocument();
  });
});

// Read shipped bytes, not fixtures: manifest paths and PNG declarations must agree.
describe("Home Screen assets", () => {
  const publicDir = resolve(process.cwd(), "public");
  const manifest = JSON.parse(readFileSync(resolve(publicDir, "manifest.webmanifest"), "utf8"));

  it("launches chats on the current origin, with standalone display and root scope", () => {
    expect(manifest.start_url).toBe("/m/chats");
    expect(manifest.scope).toBe("/");
    expect(manifest.id).toBe("/");
    expect(manifest.display).toBe("standalone");
    expect(manifest.name).toBe("Reliant");
    for (const origin of ["https://app.example.test", "https://staging.example.test"]) {
      expect(new URL(manifest.start_url, origin).origin).toBe(origin);
    }
  });

  it("ships PNGs at the declared sizes with separate any and maskable purposes", () => {
    expect(manifest.icons.map((icon: { sizes: string; purpose: string }) => [icon.sizes, icon.purpose])).toEqual([
      ["192x192", "any"], ["512x512", "any"], ["512x512", "maskable"],
    ]);
    for (const icon of [...manifest.icons, { src: "/apple-touch-icon.png", sizes: "180x180", type: "image/png" }]) {
      expect(icon.type).toBe("image/png");
      expect(icon.src).toMatch(/^\/(?!\/)/);
      const png = readFileSync(resolve(publicDir, icon.src.slice(1)));
      expect(png.subarray(0, 8).toString("hex")).toBe("89504e470d0a1a0a");
      expect(`${png.readUInt32BE(16)}x${png.readUInt32BE(20)}`).toBe(icon.sizes);
    }
  });

  it("links the manifest and iOS metadata while retaining the runtime bootstrap", () => {
    const html = readFileSync(resolve(publicDir, "../index.html"), "utf8");
    expect(html).toContain('rel="manifest" href="/manifest.webmanifest"');
    expect(html).toContain('name="apple-mobile-web-app-capable" content="yes"');
    expect(html).toContain('name="apple-mobile-web-app-title" content="Reliant"');
    expect(html).toContain('name="apple-mobile-web-app-status-bar-style" content="default"');
    expect(html).toContain('sizes="180x180" href="/apple-touch-icon.png"');
    expect(html).toContain('<script src="%BASE_URL%config.js"></script>');
    expect(html).toContain('window.__THEME_APPLIED__ = true');
    expect(html).toContain('src="/src/main.tsx"');
  });
});
