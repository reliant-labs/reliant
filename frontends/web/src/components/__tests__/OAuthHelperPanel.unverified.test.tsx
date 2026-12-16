/**
 * In Safari the panel cannot know whether the helper runs (the browser blocks
 * the probe), so it offers Login AND keeps the instructions on screen, rather
 * than a disabled Login beside "the helper is not running" forever.
 */
import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { OAuthHelperPanel } from "../OAuthHelperPanel";

const base = {
  providerName: "Claude subscription",
  available: true,
  loading: false,
  connecting: false,
  onRetry: vi.fn(),
};

describe("OAuthHelperPanel — unverified helper (Safari)", () => {
  it("offers Login, says the browser cannot check, and keeps the command", () => {
    const onConnect = vi.fn();
    render(<OAuthHelperPanel {...base} unverified onConnect={onConnect} />);

    expect(screen.getByTestId("oauth-helper-unverified")).toHaveTextContent(/can't check whether the sign-in helper is running/i);
    expect(screen.getByLabelText(/sign-in helper command/i)).toBeInTheDocument();
    const login = screen.getByRole("button", { name: /login with claude subscription/i });
    expect(login).toBeEnabled();
    fireEvent.click(login);
    expect(onConnect).toHaveBeenCalledTimes(1);
  });

  it("while signing in, shows only the progress, not the instructions", () => {
    render(<OAuthHelperPanel {...base} unverified connecting onConnect={vi.fn()} onCancel={vi.fn()} />);

    expect(screen.queryByTestId("oauth-helper-unverified")).toBeNull();
    expect(screen.queryByLabelText(/sign-in helper command/i)).toBeNull();
    expect(screen.getByText(/finish signing in to claude subscription in your browser/i)).toBeInTheDocument();
  });

  it("a verified helper shows no instructions", () => {
    render(<OAuthHelperPanel {...base} onConnect={vi.fn()} />);
    expect(screen.queryByTestId("oauth-helper-unverified")).toBeNull();
    expect(screen.queryByLabelText(/sign-in helper command/i)).toBeNull();
  });
});
