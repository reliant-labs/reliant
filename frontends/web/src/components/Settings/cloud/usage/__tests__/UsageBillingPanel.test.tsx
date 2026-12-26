import { fireEvent, render, screen, waitFor } from "@testing-library/react";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { Code, ConnectError } from "@connectrpc/connect";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { setTransport } from "@/lib/connect";
import { mockTransport } from "@/lib/test-utils";
import { billingHandlers } from "@/test/billingTransport";
import { useQueuedDeployStore } from "@/store/queuedDeployStore";
import { UsageBillingPanel } from "../UsageBillingPanel";

const mocks = vi.hoisted(() => ({ read: vi.fn(), checkout: vi.fn(), open: vi.fn(), active: { id: "org-a", role: "owner" } }));
vi.mock("@/hooks/useOrgs", () => ({ useActiveOrg: () => ({ active: mocks.active }) }));
// Leave hosting usage unserved to exercise the older-server fallback.
beforeEach(() => setTransport(mockTransport(billingHandlers({ getCurrentUserUsageBilling: (r) => mocks.read(r), createCurrentUserUsageBillingCheckout: (r) => mocks.checkout(r) }))));
afterEach(() => setTransport(null));
vi.mock("@/lib/stripeCheckout", () => ({ openCheckout: mocks.open, buildCheckoutReturnUrls: () => ({ successUrl: "https://app.test/settings/billing?tab=usage&checkout=success", cancelUrl: "https://app.test/settings/billing?tab=usage&checkout=cancelled" }) }));

beforeEach(() => {
  vi.clearAllMocks();
  mocks.active = { id: "org-a", role: "owner" };
  mocks.read.mockResolvedValue({ enabled: true, policyVersion: "p1", rates: [{ displayName: "CPU", priceCents: "9", unit: "vCPU-hour" }] });
  mocks.checkout.mockResolvedValue({ checkoutUrl: "https://checkout.stripe.test/session" });
  mocks.open.mockResolvedValue("success");
});
function mount() {
  const cache = new QueryClient({ defaultOptions: { queries: { retry: false, retryDelay: 0 }, mutations: { retry: false } } });
  const view = () => <QueryClientProvider client={cache}><UsageBillingPanel /></QueryClientProvider>;
  return { ...render(view()), view };
}
async function consent() {
  fireEvent.change(await screen.findByLabelText(/Monthly hosting budget/), { target: { value: "25.00" } });
  fireEvent.click(screen.getByRole("checkbox"));
  fireEvent.click(screen.getByRole("button", { name: /Continue to payment/ }));
}
it("submits explicit org/policy/budget and does not treat checkout success as active", async () => {
  mount();
  await screen.findByRole("checkbox");
  expect(mocks.read).toHaveBeenCalledWith(expect.objectContaining({ orgId: "org-a" }));
  expect(screen.getByText("CPU: $0.09/vCPU-hr")).toBeInTheDocument();
  expect(screen.queryByText(/cents/)).not.toBeInTheDocument();
  await consent();
  await waitFor(() => expect(mocks.checkout).toHaveBeenCalledWith(expect.objectContaining({ orgId: "org-a", policyVersion: "p1", infraBudgetCents: 2500n, successUrl: "https://app.test/settings/billing?tab=usage&checkout=success#app-hosting", cancelUrl: "https://app.test/settings/billing?tab=usage&checkout=cancelled#app-hosting" })));
  // The desktop checkout window settles on the success URL's `checkout` marker.
  await waitFor(() => expect(mocks.open).toHaveBeenCalledWith("https://checkout.stripe.test/session", "https://app.test/settings/billing?tab=usage&checkout=success#app-hosting"));
  expect(screen.queryByText("Reliant Cloud billing is active.")).not.toBeInTheDocument();
});
it("clears consent on org switch and keys the new read to that org", async () => {
  const { rerender, view } = mount();
  fireEvent.click(await screen.findByRole("checkbox"));
  mocks.active = { id: "org-b", role: "owner" };
  rerender(view());
  await waitFor(() => expect(mocks.read).toHaveBeenCalledWith(expect.objectContaining({ orgId: "org-b" })));
  expect(await screen.findByRole("checkbox")).not.toBeChecked();
  expect(mocks.checkout).not.toHaveBeenCalled();
});
it("never opens an old org's checkout after switching during creation", async () => {
  let finish!: (value: { checkoutUrl: string }) => void;
  mocks.checkout.mockImplementation(() => new Promise(resolve => { finish = resolve; }));
  const { rerender, view } = mount();
  await consent();
  await waitFor(() => expect(mocks.checkout).toHaveBeenCalled());
  mocks.active = { id: "org-b", role: "owner" };
  rerender(view());
  await waitFor(() => expect(mocks.read).toHaveBeenCalledWith(expect.objectContaining({ orgId: "org-b" })));
  finish({ checkoutUrl: "https://checkout.stripe.test/old-org" });
  await waitFor(() => expect(screen.getByRole("checkbox")).not.toBeChecked());
  expect(mocks.open).not.toHaveBeenCalled();
});
it("shows an actionable error when checkout returns no URL", async () => {
  mocks.checkout.mockResolvedValue({ checkoutUrl: "" });
  mount();
  await consent();
  expect(await screen.findByRole("alert")).toHaveTextContent(/Checkout could not be completed/);
  expect(mocks.open).not.toHaveBeenCalled();
});
it("keeps disabled billing recoverable without offering checkout or a machine purchase", async () => {
  mocks.read.mockResolvedValue({ enabled: false });
  mount();
  expect(await screen.findByText("Reliant Cloud billing isn’t available yet.")).toBeInTheDocument();
  expect(screen.getByTestId("hosting-billing-unavailable").textContent).not.toMatch(/machine plan/i);
  expect(screen.getByTestId("hosting-billing-contact-support")).toBeInTheDocument();
  expect(screen.queryByRole("checkbox")).not.toBeInTheDocument();
  mocks.read.mockResolvedValue({ enabled: true, policyVersion: "p1", rates: [{ displayName: "CPU", priceCents: "9", unit: "vCPU-hour" }] });
  fireEvent.click(screen.getByRole("button", { name: "Check billing status" }));
  expect(await screen.findByRole("checkbox")).not.toBeChecked();
  expect(mocks.checkout).not.toHaveBeenCalled();
});
it("keeps genuine read failures actionable rather than treating them as disabled billing", async () => {
  mocks.read.mockRejectedValue(new ConnectError("temporary outage", Code.Unavailable));
  mount();
  expect(await screen.findByRole("alert")).toHaveTextContent(/Could not verify Reliant Cloud billing/);
  expect(screen.queryByRole("checkbox")).not.toBeInTheDocument();
  mocks.read.mockResolvedValue({ enabled: false });
  fireEvent.click(screen.getByRole("button", { name: "Check billing status" }));
  expect(await screen.findByText("Reliant Cloud billing isn’t available yet.")).toBeInTheDocument();
  expect(screen.queryByRole("alert")).not.toBeInTheDocument();
});
it("discloses the server's free egress allowance and monthly minimum, never its own", async () => {
  mocks.read.mockResolvedValue({
    enabled: true, policyVersion: "p1", minimumMonthlyCents: 500n,
    rates: [{ resourceKind: "egress_gib", displayName: "Internet egress", priceCents: "15", unit: "GiB", includedMonthly: "10" }],
  });
  mount();
  expect(await screen.findByText("Internet egress: $0.15/GB after 10 GB free each month")).toBeInTheDocument();
  expect(screen.getByTestId("hosting-minimum")).toHaveTextContent("A $5 minimum applies in any month with hosting usage.");
  expect(screen.queryByText(/no base fee/i)).not.toBeInTheDocument();
});
it("offers the server's launch credit and names the deploys waiting in this org only", async () => {
  mocks.read.mockResolvedValue({
    enabled: true, policyVersion: "p1", launchCredit: { offerCents: 1000n },
    rates: [{ displayName: "CPU", priceCents: "9", unit: "vCPU-hour" }],
  });
  const waiting = (forgeProject: string, orgId: string) => ({ forgeProject, orgId, envId: "e1", envName: "prod", queued: true });
  useQueuedDeployStore.setState({ watched: { a: waiting("shop", "org-a"), b: waiting("other", "org-b") } as never });
  mount();
  expect(await screen.findByTestId("hosting-credit")).toHaveTextContent("one-time $10 credit");
  expect(screen.getByTestId("hosting-waiting-deploys")).toHaveTextContent("shop · prod");
  expect(screen.getByTestId("hosting-waiting-deploys")).not.toHaveTextContent("other");
  useQueuedDeployStore.getState().reset();
});
it("states no minimum or allowance the server did not send", async () => {
  mount();
  await screen.findByRole("checkbox");
  expect(screen.queryByTestId("hosting-minimum")).not.toBeInTheDocument();
  expect(screen.queryByText(/free each month/)).not.toBeInTheDocument();
});
it("after a hosting checkout this session started, confirms queued deploys go out once the server says active", async () => {
  sessionStorage.setItem("reliant.hostingCheckout.org-a", "1");
  mocks.read.mockResolvedValue({ enabled: true, policyVersion: "p1", rates: [], agreement: { id: "a1", status: "active", infraBudgetCents: 5000n } });
  mount();
  expect(await screen.findByTestId("hosting-activated-notice")).toHaveTextContent(/now goes out on its own/);
  fireEvent.click(screen.getByRole("button", { name: "Dismiss" }));
  expect(screen.queryByTestId("hosting-activated-notice")).not.toBeInTheDocument();
  expect(sessionStorage.getItem("reliant.hostingCheckout.org-a")).toBeNull();
});
it("never claims activation while the agreement is still pending", async () => {
  sessionStorage.setItem("reliant.hostingCheckout.org-a", "1");
  mocks.read.mockResolvedValue({ enabled: true, policyVersion: "p1", rates: [], agreement: { id: "a1", status: "pending", infraBudgetCents: 5000n } });
  mount();
  await screen.findByText(/Checkout isn’t finished/);
  expect(screen.queryByTestId("hosting-activated-notice")).not.toBeInTheDocument();
  sessionStorage.clear();
});
