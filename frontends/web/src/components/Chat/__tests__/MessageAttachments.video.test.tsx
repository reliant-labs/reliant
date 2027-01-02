// Copyright (c) 2027 Reliant Labs
/** A video a person sent plays in their message; other files stay chips. */
import { render, screen } from "@testing-library/react";
import { expect, it, vi } from "vitest";

vi.mock("../../../lib/connect", async (original) => ({ ...(await original<object>()), reliantApiBaseUrl: () => "https://api.test" }));
vi.mock("../../../api/authProvider", () => ({ getAuthTokenProvider: () => ({ getToken: async () => null }) }));

import { MessageAttachments } from "../MessageAttachments";
import type { Attachment } from "../../../types/chat";

const file = (id: string, filename: string, mimeType: string) => ({ id, filename, mimeType, size: BigInt(3) }) as unknown as Attachment;

it("plays a sent video and keeps the other files as chips", async () => {
  render(<MessageAttachments isUser attachments={[file("v1", "demo.mp4", "video/mp4"), file("d1", "spec.pdf", "application/pdf")]} />);

  expect(await screen.findByTestId("generated-video")).toHaveAttribute("src", "https://api.test/api/attachments/v1/content");
  expect(screen.getByTitle("spec.pdf")).toBeInTheDocument();
  expect(screen.queryByTitle("demo.mp4")).not.toBeInTheDocument();
});

it("leaves no empty chip row beside a video alone", async () => {
  const { container } = render(<MessageAttachments attachments={[file("v1", "demo.mp4", "video/mp4")]} />);
  await screen.findByTestId("generated-video");
  expect(container.querySelector(".flex-wrap")).toBeNull();
});
