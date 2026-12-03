/**
 * A panel that cannot work says WHY and offers a way out.
 *
 * The helper runs on the user's own computer. For a browser user with no
 * machine on their account the old panel showed install steps and a Retry
 * button — and Retry could never succeed — while the app asked the server every
 * two seconds and was refused. Each reason now has its own sentence, a stopped
 * poll says so, and an alternative that needs no helper is offered inline.
 */
import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import { OAuthHelperPanel } from "../OAuthHelperPanel";

const base = {
  providerName: "Claude subscription",
  available: false,
  loading: false,
  connecting: false,
  onRetry: vi.fn(),
  onConnect: vi.fn(),
};

describe("OAuthHelperPanel — why it is unavailable", () => {
  // A real user ran `reliant auth serve` from this panel believing it would
  // connect their machine, and waited for a machine that never appeared.
  it("no machine on the account: says the helper does NOT connect one, and links to where one is connected", () => {
    render(<OAuthHelperPanel {...base} problem="no_machine" />);

    const problem = screen.getByTestId("oauth-helper-problem");
    expect(problem).toHaveTextContent(/no machine is connected to your account/i);
    expect(problem).toHaveTextContent(/handles only the sign-in, and does not connect a machine/i);
    const link = screen.getByTestId("oauth-helper-connect-machine");
    expect(link).toHaveTextContent(/connect a machine/i);
    expect(link).toHaveAttribute("href", "/settings/machines");
  });

  it("the command step says what the helper is for, whatever the problem", () => {
    render(<OAuthHelperPanel {...base} />);

    expect(screen.getByText(/handles the Claude subscription sign-in only\. It does not connect a machine/i)).toBeInTheDocument();
  });

  it("names the browser blocking localhost as a cause when the probe fails", () => {
    const { rerender } = render(<OAuthHelperPanel {...base} problem="not_running" />);
    expect(screen.getByTestId("oauth-helper-browser-hint")).toHaveTextContent(/browser may be blocking localhost/i);

    // A machine that is not answering is not the browser's doing.
    rerender(<OAuthHelperPanel {...base} problem="machine_offline" />);
    expect(screen.queryByTestId("oauth-helper-browser-hint")).toBeNull();
  });

  it("only offers 'Connect a machine' when the account has none", () => {
    render(<OAuthHelperPanel {...base} problem="not_colocated" />);

    expect(screen.queryByTestId("oauth-helper-connect-machine")).toBeNull();
  });

  it("machine offline: says to check that it is still running", () => {
    render(<OAuthHelperPanel {...base} problem="machine_offline" />);

    expect(screen.getByTestId("oauth-helper-problem")).toHaveTextContent(/not answering/i);
  });

  it("machine elsewhere: says the helper must run on THIS computer", () => {
    render(<OAuthHelperPanel {...base} problem="not_colocated" />);

    expect(screen.getByTestId("oauth-helper-problem")).toHaveTextContent(/not this computer/i);
  });

  it("when the server stopped being asked, says the page still watches for the helper — and Retry still works", () => {
    const onRetry = vi.fn();
    render(<OAuthHelperPanel {...base} onRetry={onRetry} problem="no_machine" stopped />);

    const problem = screen.getByTestId("oauth-helper-problem");
    expect(problem).toHaveTextContent(/keeps watching for the helper/i);
    expect(problem).not.toHaveTextContent(/stopped checking/i);
    fireEvent.click(screen.getByRole("button", { name: /retry/i }));
    expect(onRetry).toHaveBeenCalledTimes(1);
  });

  it("offers the alternative inline, so a user with no computer to run it on is not stuck", () => {
    const onClick = vi.fn();
    render(
      <OAuthHelperPanel {...base} problem="no_machine" alternative={{ label: "Use Reliant credit instead", onClick }} />,
    );

    fireEvent.click(screen.getByRole("button", { name: /use reliant credit instead/i }));
    expect(onClick).toHaveBeenCalledTimes(1);
  });

  it("says nothing extra before the first answer, while loading, or once available", () => {
    const { rerender } = render(<OAuthHelperPanel {...base} />);
    expect(screen.queryByTestId("oauth-helper-problem")).toBeNull();

    rerender(<OAuthHelperPanel {...base} loading problem="no_machine" />);
    expect(screen.queryByTestId("oauth-helper-problem")).toBeNull();

    rerender(<OAuthHelperPanel {...base} available problem={null} />);
    expect(screen.queryByTestId("oauth-helper-problem")).toBeNull();
  });
});

describe("OAuthHelperPanel — never a dead end", () => {
  it("offers to continue now and connect later, as the primary action", () => {
    const onClick = vi.fn();
    render(
      <OAuthHelperPanel
        {...base}
        problem="no_machine"
        later={{ label: "Continue, and connect Claude subscription later", onClick }}
      />,
    );

    fireEvent.click(screen.getByRole("button", { name: /connect claude subscription later/i }));
    expect(onClick).toHaveBeenCalledTimes(1);
  });

  it("disables 'later' while it is saving", () => {
    render(<OAuthHelperPanel {...base} problem="no_machine" later={{ label: "Continue later", onClick: vi.fn(), busy: true }} />);

    expect(screen.getByRole("button", { name: /continue later/i })).toBeDisabled();
  });

  it("puts the API-key alternative first and the credit link after it, smaller", () => {
    render(
      <OAuthHelperPanel
        {...base}
        problem="no_machine"
        alternative={{ label: "Use an API key instead", onClick: vi.fn() }}
        secondaryAlternative={{ label: "or use Reliant credit", onClick: vi.fn() }}
      />,
    );

    const key = screen.getByRole("button", { name: /use an api key instead/i });
    const credit = screen.getByRole("button", { name: /or use reliant credit/i });
    expect(key.compareDocumentPosition(credit) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(credit.className).toMatch(/text-xs/);
    expect(key.className).not.toMatch(/text-xs/);
  });
});

