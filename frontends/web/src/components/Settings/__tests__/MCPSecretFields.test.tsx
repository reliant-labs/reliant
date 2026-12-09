import { describe, expect, it, vi } from "vitest";
import { useState } from "react";
import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

import { MCPSecretInput, MASKED_SECRET_PREFIX } from "../MCPSecretInput";
import { MCPSetupWizard } from "../MCPSetupWizard";
import { MCPCustomServerModal } from "../MCPCustomServerModal";
import type { RecommendedServer } from "../../../hooks/mcp-queries";

vi.mock("sonner", () => ({ toast: { success: vi.fn(), error: vi.fn(), info: vi.fn() } }));

const MASKED = `${MASKED_SECRET_PREFIX}wxyz`;

function Harness({ initial }: { initial: string }) {
  const [value, setValue] = useState(initial);
  return (
    <>
      <MCPSecretInput value={value} onChange={setValue} aria-label="API key" />
      <output data-testid="value">{value}</output>
    </>
  );
}

describe("MCPSecretInput", () => {
  it("types into a password field", async () => {
    render(<Harness initial="" />);
    const input = screen.getByLabelText("API key");
    expect(input).toHaveAttribute("type", "password");
    await userEvent.setup().type(input, "new-secret");
    expect(screen.getByTestId("value")).toHaveTextContent("new-secret");
  });

  it("shows a stored value masked and read-only until Replace is pressed", async () => {
    const user = userEvent.setup();
    render(<Harness initial={MASKED} />);

    const stored = screen.getByLabelText("API key (stored, hidden)");
    expect(stored).toHaveValue(MASKED);
    expect(stored).toHaveAttribute("readonly");

    await user.click(screen.getByRole("button", { name: "Replace" }));
    const replacement = screen.getByLabelText("API key");
    expect(replacement).toHaveValue("");
    expect(replacement).toHaveAttribute("type", "password");
    await user.type(replacement, "rotated");
    expect(screen.getByTestId("value")).toHaveTextContent("rotated");
  });
});

const server: RecommendedServer = {
  name: "github",
  displayName: "GitHub",
  description: "GitHub tools",
  category: "dev",
  config: { command: "npx", args: ["-y", "server-github"], type: "stdio" },
  configFields: [{ key: "GITHUB_TOKEN", label: "GitHub token", type: "password", required: true }],
  installed: true,
};

describe("MCPSetupWizard editing a stored secret", () => {
  it("sends the masked value back untouched when the user changes nothing", async () => {
    const onUpdate = vi.fn().mockResolvedValue(undefined);
    render(
      <MCPSetupWizard
        mode="edit"
        server={server}
        currentConfig={{ GITHUB_TOKEN: MASKED }}
        onInstall={vi.fn()}
        onUpdate={onUpdate}
        onClose={vi.fn()}
      />,
    );

    expect(screen.queryByDisplayValue(/ghp_/)).not.toBeInTheDocument();
    expect(screen.getByDisplayValue(MASKED)).toHaveAttribute("readonly");

    await userEvent.setup().click(screen.getByRole("button", { name: "Update" }));
    expect(onUpdate).toHaveBeenCalledWith({ GITHUB_TOKEN: MASKED });
  });

  it("sends the new value once the user replaces it", async () => {
    const user = userEvent.setup();
    const onUpdate = vi.fn().mockResolvedValue(undefined);
    render(
      <MCPSetupWizard
        mode="edit"
        server={server}
        currentConfig={{ GITHUB_TOKEN: MASKED }}
        onInstall={vi.fn()}
        onUpdate={onUpdate}
        onClose={vi.fn()}
      />,
    );

    await user.click(screen.getByRole("button", { name: "Replace" }));
    await user.type(screen.getByLabelText("GitHub token"), "ghp_rotated");
    await user.click(screen.getByRole("button", { name: "Update" }));
    expect(onUpdate).toHaveBeenCalledWith({ GITHUB_TOKEN: "ghp_rotated" });
  });
});

describe("MCPCustomServerModal", () => {
  it("takes env and header values in password fields", () => {
    render(<MCPCustomServerModal onClose={vi.fn()} onSave={vi.fn()} />);
    expect(screen.getByLabelText("Environment variable 1 value")).toHaveAttribute("type", "password");
    expect(screen.getByLabelText("Header 1 value")).toHaveAttribute("type", "password");
  });
});
