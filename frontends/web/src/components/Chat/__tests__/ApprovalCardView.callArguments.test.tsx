import { render, screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";

import { ApprovalCardView } from "../ApprovalCardView";

describe("ApprovalCardView call arguments", () => {
  it("shows the call's full arguments behind a disclosure when the card carries them", () => {
    const full = JSON.stringify({ campaign: { name: "Launch", budget_micros: 5_000_000 } }, null, 2);
    render(<ApprovalCardView title="Cogny: Create campaign" bodyMarkdown="Reliant will call `cogny__create_campaign` with: …" callArguments={full} />);
    const disclosure = screen.getByTestId("approval-call-arguments");
    expect(disclosure.querySelector("summary")?.textContent).toBe("All arguments");
    expect(disclosure.querySelector("pre")?.textContent).toBe(full);
  });

  it("has no disclosure when the body already shows the arguments whole", () => {
    render(<ApprovalCardView title="Cogny: Pause campaign" bodyMarkdown="Reliant will call `cogny__pause` with: {}" />);
    expect(screen.queryByTestId("approval-call-arguments")).toBeNull();
  });
});
