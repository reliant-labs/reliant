/**
 * The add-an-email prompt over the page that was refused, end to end: the real
 * interceptor, modal layer, prompt and restore dialog. Only the server and the
 * sign-in provider are fakes, and the server learns an address the way the
 * control plane does: from the token of a signed-in rpc.
 */
import { Code, ConnectError, createRouterTransport, type Interceptor } from "@connectrpc/connect";
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("@tanstack/react-router", () => ({
  useLocation: () => ({ pathname: "/console" }),
  useNavigate: () => vi.fn(),
  useSearch: () => ({}),
}));
vi.mock("@/services/controlPlane/config", () => ({ CONTROL_PLANE_API_URL: "https://admin.example.test", hasControlPlane: true }));

import { setAuthTokenProvider } from "@/api/authProvider";
import { __resetUpgradeModalGuardForTests, upgradeInterceptor } from "@/api/upgradeInterceptor";
import { RestoreDialog } from "@/components/Forge/Data/Backups/RestoreDialog";
import type { BackupsView } from "@/components/Forge/Data/Backups/backupsModel";
import { DeployService } from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import { UserService } from "@/gen/controlplane/services/user/v1/user_pb";
import { setTransport } from "@/lib/connect";
import { toast } from "@/lib/toast-manager";
import { useAuthStore } from "@/store/authStore";
import { useModalStore } from "@/store/modalStore";

import { ModalLayer } from "../ModalLayer";

const REFUSAL = "Add an email address to your account before you publish.";
const VIEW = { window: null, rows: [] } as unknown as BackupsView;
const SOURCE = {
  orgId: "org-1",
  project: "shop",
  environment: "prod",
  environmentId: "env-prod",
  database: "shop",
  storageGib: null,
  taken: new Set<string>(),
};

let token: string;
let refreshable: boolean;
let serverKnowsAddress: boolean;
let refuseWith: () => ConnectError;
let calls: string[];
const linkEmailIdentity = vi.fn();
const onClose = vi.fn();

const bearer: Interceptor = (next) => (req) => {
  req.header.set("authorization", token);
  return next(req);
};

function renderDialog() {
  return render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <RestoreDialog open onClose={onClose} source={SOURCE} view={VIEW} />
      <ModalLayer />
    </QueryClientProvider>,
  );
}

const nameField = () => screen.getByTestId<HTMLInputElement>("restore-name");
const prompt = () => screen.findByRole("dialog", { name: "Finish setting up your account" });

async function pressRestore(user: ReturnType<typeof userEvent.setup>) {
  await user.clear(nameField());
  await user.type(nameField(), "shop-before-migration");
  await user.click(screen.getByTestId("restore-submit"));
}

async function addEmail(user: ReturnType<typeof userEvent.setup>) {
  const dialog = await prompt();
  await user.type(within(dialog).getByLabelText("Email address"), "ada@example.test");
  await user.type(within(dialog).getByLabelText("Password"), "Correct-horse-1");
  await user.type(within(dialog).getByLabelText("Confirm Password"), "Correct-horse-1");
  await user.click(within(dialog).getByRole("button", { name: "Save my account" }));
}

beforeEach(() => {
  token = "guest";
  refreshable = true;
  serverKnowsAddress = false;
  calls = [];
  refuseWith = () => new ConnectError(REFUSAL, Code.FailedPrecondition, { "x-forge-error-reason": "account_required" });
  setAuthTokenProvider({
    getToken: async () => token,
    hasSession: async () => true,
    refresh: async () => {
      calls.push("refresh");
      if (!refreshable) return null;
      token = "with address";
      return token;
    },
  });
  setTransport(
    createRouterTransport(
      ({ service }) => {
        service(DeployService, {
          restoreManagedDatabase: () => {
            calls.push("restore");
            if (!serverKnowsAddress) throw refuseWith();
            return { restore: { targetDatabase: "shop-before-migration" } };
          },
        });
        service(UserService, {
          getCurrentUser: (_req, ctx) => {
            calls.push("getCurrentUser");
            serverKnowsAddress ||= ctx.requestHeader.get("authorization") === "with address";
            return {};
          },
        });
      },
      { transport: { interceptors: [bearer, upgradeInterceptor] } },
    ),
  );
  linkEmailIdentity.mockReset().mockResolvedValue({ verificationRequired: false });
  onClose.mockReset();
  useAuthStore.setState({ user: { id: "u1", is_anonymous: true } as never, linkEmailIdentity });
  vi.spyOn(toast, "success").mockImplementation(() => undefined);
});

afterEach(() => {
  act(() => useModalStore.getState().closeModal());
  useAuthStore.setState({ user: null });
  __resetUpgradeModalGuardForTests();
  setTransport(null);
  setAuthTokenProvider(null);
  vi.restoreAllMocks();
});

describe("the add-an-email prompt over the page that was refused", () => {
  it("opens on top of an open dialog, and closing it returns there with the input kept", async () => {
    const user = userEvent.setup();
    renderDialog();
    await pressRestore(user);

    const dialog = await prompt();
    expect(dialog).toHaveTextContent(REFUSAL);
    // The top dialog holds the focus and answers Escape; the one under it stays.
    await waitFor(() => expect(dialog).toContainElement(document.activeElement as HTMLElement));
    await user.keyboard("{Escape}");

    await waitFor(() => expect(dialog).not.toBeInTheDocument());
    expect(onClose).not.toHaveBeenCalled();
    expect(nameField().value).toBe("shop-before-migration");
    expect(screen.getByTestId("restore-error")).toHaveTextContent(REFUSAL);
    expect(screen.getByTestId("restore-submit")).toBeEnabled();
    expect(calls).toEqual(["restore"]);
  });

  it("sends nothing again after the link, and the next press is not refused for an old token", async () => {
    const user = userEvent.setup();
    renderDialog();
    await pressRestore(user);
    await addEmail(user);

    await waitFor(() => expect(toast.success).toHaveBeenCalledWith("Email added. Nothing was sent again: try once more."));
    expect(calls).toEqual(["restore", "refresh", "getCurrentUser"]);
    expect(screen.queryByRole("dialog", { name: "Finish setting up your account" })).not.toBeInTheDocument();
    expect(nameField().value).toBe("shop-before-migration");

    await user.click(screen.getByTestId("restore-submit"));
    expect(await screen.findByTestId("restore-sent")).toBeInTheDocument();
    expect(calls.filter((c) => c === "restore")).toHaveLength(2);
  });

  it("says so when the session could not be refreshed, and still sends nothing", async () => {
    refreshable = false;
    const user = userEvent.setup();
    renderDialog();
    await pressRestore(user);
    await addEmail(user);

    await waitFor(() =>
      expect(toast.success).toHaveBeenCalledWith("Email added. If it is still refused, reload the page and try once more."),
    );
    expect(calls).toEqual(["restore", "refresh"]);
  });

  it("does not open for another refusal", async () => {
    refuseWith = () => new ConnectError("restores are switched off", Code.FailedPrecondition, { "x-forge-error-reason": "restores_disabled" });
    const user = userEvent.setup();
    renderDialog();
    await pressRestore(user);
    expect(await screen.findByTestId("restore-error")).toHaveTextContent("restores are switched off");
    expect(useModalStore.getState().activeModal).toBeNull();
  });
});
