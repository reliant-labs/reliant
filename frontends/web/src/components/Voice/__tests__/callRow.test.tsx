// Copyright (c) 2026 Reliant Labs

/** One row for the call, whichever of the app's frames is on screen. */

import { act, render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";

import { SurfaceProvider } from "../../../lib/surfaceContext";
import { MARKED_SELECTOR } from "../../Onboarding/guideClearance";

vi.mock("../AwayCallBar", () => ({ AwayCallBar: () => <p data-testid="row">call</p> }));
const { PhoneCallRow, RootCallRow } = await import("../CallRow");

const app = (surface: "desktop" | "mobile", phoneShell: boolean) => (
  <SurfaceProvider surface={surface}>
    {phoneShell && <PhoneCallRow />}
    <RootCallRow />
  </SurfaceProvider>
);

it("the desktop has the root's", () => {
  render(app("desktop", false));
  expect(screen.getAllByTestId("row")).toHaveLength(1);
  expect(screen.queryByTestId("voice-row-over-page")).toBeNull();
});

it("a phone has its shell's, and the root's over the page while the shell is not there", async () => {
  const view = render(app("mobile", true));
  await act(async () => undefined);
  expect(screen.getAllByTestId("row")).toHaveLength(1);
  expect(screen.queryByTestId("voice-row-over-page")).toBeNull();
  view.rerender(app("mobile", false)); // a loading screen, or an error in its place
  await act(async () => undefined);
  expect(screen.getAllByTestId("row")).toHaveLength(1);
  expect(screen.getByTestId("voice-row-over-page")).toBeInTheDocument();
  view.rerender(app("mobile", true));
  await act(async () => undefined);
  expect(screen.getAllByTestId("row")).toHaveLength(1);
  expect(screen.queryByTestId("voice-row-over-page")).toBeNull();
});

it("a phone's is marked for toasts to start under, over the page too", async () => {
  const view = render(app("mobile", true));
  expect(screen.getByTestId("row").closest(MARKED_SELECTOR)).not.toBeNull();
  view.rerender(app("mobile", false));
  await act(async () => undefined);
  expect(screen.getByTestId("row").closest(MARKED_SELECTOR)).not.toBeNull();
});

it("a phone on its way to a desktop page has one, not two", async () => {
  const view = render(app("mobile", true));
  view.rerender(app("desktop", true));
  await act(async () => undefined);
  expect(screen.getAllByTestId("row")).toHaveLength(1);
  view.rerender(app("desktop", false));
  await act(async () => undefined);
  expect(screen.getAllByTestId("row")).toHaveLength(1);
});
