// Copyright (c) 2026 Reliant Labs

/**
 * Toast buttons are clicked with fireEvent, not userEvent: sonner's pointerdown
 * handler calls setPointerCapture, which jsdom does not implement.
 */

import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { toast } from "sonner";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { Toaster } from "@/lib/toast";

import { LocalSignInWatch } from "../LocalSignInWatch";

const state = vi.hoisted(() => ({
  identity: null as { isAnonymous: boolean } | null,
  navigate: vi.fn(),
  signOut: vi.fn(async () => {}),
}));

vi.mock("@tanstack/react-router", () => ({ useNavigate: () => state.navigate }));
vi.mock("@/lib/auth/use-auth", () => ({ useAuthIdentity: () => state.identity }));
vi.mock("@/store/authStore", () => ({ useAuthStore: { getState: () => ({ signOut: state.signOut }) } }));

const TITLE = "This computer's sign-in is no longer valid";
let say: (refused: boolean) => void = () => {};

function desktop(refusedNow: boolean) {
  vi.stubGlobal("electronAPI", {
    isDaemonSignInRefused: async () => refusedNow,
    onDaemonSignInRefused: (callback: (refused: boolean) => void) => {
      say = callback;
      return () => {};
    },
  });
}

async function mount() {
  render(
    <>
      <Toaster />
      <LocalSignInWatch />
    </>,
  );
  await act(async () => {});
}

beforeEach(() => {
  state.identity = { isAnonymous: false };
  state.navigate.mockClear();
  state.signOut.mockReset().mockResolvedValue(undefined);
});

afterEach(() => {
  act(() => void toast.dismiss());
  cleanup();
  vi.unstubAllGlobals();
});

it("says so when the app starts with a refused sign-in, and signs out from there", async () => {
  desktop(true);
  await mount();

  expect(await screen.findByText(TITLE)).toBeInTheDocument();
  fireEvent.click(screen.getByRole("button", { name: "Sign out" }));
  await waitFor(() => expect(state.navigate).toHaveBeenCalledWith({ to: "/auth", search: { redirect: undefined } }));
  expect(state.signOut).toHaveBeenCalledOnce();
});

it("says so when the sign-in is refused while the app runs, until the computer is connected again", async () => {
  desktop(false);
  await mount();
  expect(screen.queryByText(TITLE)).toBeNull();

  act(() => say(true));
  expect(await screen.findByText(TITLE)).toBeInTheDocument();
  act(() => say(false));
  await waitFor(() => expect(screen.queryByText(TITLE)).toBeNull());
});

it("sends a guest to save the account and never signs them out", async () => {
  state.identity = { isAnonymous: true };
  desktop(true);
  await mount();

  fireEvent.click(await screen.findByRole("button", { name: "Save account" }));
  expect(state.navigate).toHaveBeenCalledWith({ to: "/upgrade", search: { returnTo: "/" } });
  expect(screen.queryByRole("button", { name: "Sign out" })).toBeNull();
  expect(state.signOut).not.toHaveBeenCalled();
});

it("stays on the page when the sign-out fails, and says so", async () => {
  state.signOut.mockRejectedValue(new Error("offline"));
  desktop(true);
  await mount();

  fireEvent.click(await screen.findByRole("button", { name: "Sign out" }));
  expect(await screen.findByText("Couldn't sign out. Please try again.")).toBeInTheDocument();
  expect(state.navigate).not.toHaveBeenCalled();
});

it.each([
  ["nobody is signed in", () => { state.identity = null; desktop(true); }],
  ["the app runs in a browser", () => vi.stubGlobal("electronAPI", undefined)],
  ["the desktop app is too old to say", () => vi.stubGlobal("electronAPI", {})],
])("says nothing when %s", async (_when, arrange) => {
  arrange();
  await mount();
  expect(screen.queryByText(TITLE)).toBeNull();
});
