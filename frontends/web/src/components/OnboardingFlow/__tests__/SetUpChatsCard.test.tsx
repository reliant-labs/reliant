/**
 * The card says why a chat needs a computer, offers the cloud only where this
 * build hosts sandboxes, and always leaves the way to chat without a project.
 */
import { render, screen } from "@testing-library/react";
import { beforeEach, describe, expect, it, vi } from "vitest";

const caps = vi.hoisted(() => ({ cloudDaemons: true }));
vi.mock("@/services/controlPlane/capabilities", () => ({ capabilities: caps }));

import { SetUpChatsCard } from "../SetUpChatsCard";

const card = (hasMachine = false) => {
  render(<SetUpChatsCard setup="connect-machine" hasMachine={hasMachine} variant="page" onNavigate={vi.fn()} />);
  return screen.getByTestId("set-up-chats-card");
};

beforeEach(() => {
  caps.cloudDaemons = true;
});

describe("SetUpChatsCard", () => {
  it("says what the computer is for, and that it can be yours or in the cloud", () => {
    expect(card()).toHaveTextContent("it's where they read and change your code. Use yours or one in the cloud.");
    expect(screen.getByRole("link", { name: "Chat without a project" })).toBeInTheDocument();
  });

  it("offers only your own where this build hosts no sandboxes", () => {
    caps.cloudDaemons = false;
    expect(card()).toHaveTextContent("Connect yours to start chatting.");
    expect(screen.queryByText(/cloud/i)).toBeNull();
  });

  it("asks a person with a machine that is not ready to check it", () => {
    expect(card(true)).toHaveTextContent("Yours can't run chats right now");
    expect(screen.getByRole("link", { name: "Check machine" })).toBeInTheDocument();
  });
});
