/** Rotating an LLM key: a refusal is shown, whatever its reason, and the key can be rotated again. */
import { Code, ConnectError } from "@connectrpc/connect";
import { fireEvent, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { LLMKeyStatus } from "@/gen/controlplane/controlplane/v1/shared_pb";
import { setTransport } from "@/lib/connect";
import { mockTransport, renderWithTransport } from "@/lib/test-utils";
import { useActiveOrgStore } from "@/store/activeOrgStore";

vi.mock("@/services/controlPlane/config", () => ({ CONTROL_PLANE_API_URL: "https://admin.example.test", hasControlPlane: true }));
vi.mock("@/services/controlPlane/reliantAI", async (original) => ({
  ...(await original<Record<string, unknown>>()),
  reliantAIAvailable: true,
}));
vi.mock("@/hooks/useGoToBilling", () => ({ useGoToBilling: () => vi.fn() }));
vi.mock("@/hooks/useOrgs", () => ({ useActiveOrg: () => ({ activeOrgId: "org-a" }) }));
const query = (data: unknown) => ({ data, isLoading: false, error: null, refetch: vi.fn() });
vi.mock("@/hooks/useReliantAIQueries", async (original) => ({
  ...(await original<Record<string, unknown>>()),
  useReliantOverview: () => query({ allowedModels: [] }),
  useWalletOverview: () => query({ wallet: { balanceUsdNanos: 1_000_000_000n } }),
  useLLMKeys: () => query([{ id: "key", name: "App key", status: LLMKeyStatus.LLM_KEY_STATUS_ACTIVE, models: [] }]),
  useAvailableModels: () => query([]),
  useLLMSpend: () => query({ entries: [], totalSpend: 0 }),
}));
import { ReliantAISection } from "../reliantAI";

afterEach(() => setTransport(null));

function rotate() {
  fireEvent.click(screen.getByRole("button", { name: /^rotate$/i }));
  fireEvent.click(screen.getByRole("button", { name: "Rotate key" }));
}

it.each([
  ["Add an email address to your account first.", Code.FailedPrecondition, "account_required"],
  ["only an admin may rotate keys", Code.PermissionDenied, "admin_required"],
])("says why the key was not rotated: %s", async (text, code, reason) => {
  useActiveOrgStore.setState({ userId: "alice", chosenId: "org-a", effectiveId: "org-a" });
  const rotateLLMKey = vi
    .fn()
    .mockImplementationOnce(() => {
      throw new ConnectError(text, code, { "x-forge-error-reason": reason });
    })
    .mockReturnValue({ plaintextKey: "test-only-secret" });
  renderWithTransport(<ReliantAISection />, { transport: mockTransport({ "LLMGatewayService.RotateLLMKey": rotateLLMKey }) });

  rotate();
  const alert = await screen.findByRole("alert");
  expect(alert).toHaveTextContent("The key was not rotated.");
  expect(alert).toHaveTextContent(text);

  rotate();
  expect(await screen.findByText("test-only-secret")).toBeInTheDocument();
  expect(screen.queryByRole("alert")).not.toBeInTheDocument();
});
