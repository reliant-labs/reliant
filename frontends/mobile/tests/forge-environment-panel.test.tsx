import { expect, it, jest } from "@jest/globals";
import { act, create } from "react-test-renderer";
import { Text } from "react-native";
import {
  createEnvironmentVerifier,
  ForgeEnvironmentPanel,
} from "../src/components/forge-environment-panel";
import { listForgeApps, listForgeEnvironments } from "../src/lib/forge-roster";
import { listMyOrganizations } from "../src/lib/organizations";

jest.mock("../src/lib/forge-roster", () => ({
  listForgeApps: jest.fn(),
  listForgeEnvironments: jest.fn(),
}));
jest.mock("../src/lib/organizations", () => ({ listMyOrganizations: jest.fn() }));
jest.mock("../src/lib/theme", () => ({
  usePalette: () => ({ ink: "black", quiet: "gray", action: "blue", surface: "white" }),
}));
const scope = { orgId: "o", project: "app", environmentId: "old" };
const membership = {
  organizations: [{ id: "o", name: "Org", isDefault: false }],
  defaultOrgId: "o",
};

it("shares in-flight verification but retires a replaced same-name environment", async () => {
  jest.mocked(listMyOrganizations).mockResolvedValue(membership);
  jest.mocked(listForgeApps).mockResolvedValue({ orgId: "o", apps: ["app"] });
  jest.mocked(listForgeEnvironments).mockResolvedValue([{ id: "new", name: "production" }]);
  const retire = jest.fn();
  const verifier = createEnvironmentVerifier(scope, retire);
  const results = await Promise.allSettled([verifier.verify(), verifier.verify()]);
  expect(results.map((r) => r.status)).toEqual(["rejected", "rejected"]);
  expect(retire).toHaveBeenCalledTimes(1);
  expect(listForgeEnvironments).toHaveBeenCalledTimes(1);
  verifier.stop();
});

it("does not read until opened and ignores a late read after close", async () => {
  const verify = jest.fn<() => Promise<void>>().mockResolvedValue(undefined);
  let resolve!: (value: unknown) => void;
  const read = jest.fn<(signal: AbortSignal) => Promise<unknown>>().mockImplementation(
    () =>
      new Promise((r) => {
        resolve = r;
      }),
  );
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(
      <ForgeEnvironmentPanel
        label="Example"
        verify={verify}
        signal={new AbortController().signal}
        read={read}
        decode={(body) => String(body)}
        render={(value) => <Text>{value}</Text>}
      />,
    );
  });
  expect(read).not.toHaveBeenCalled();
  const button = () => tree.root.findByProps({ accessibilityLabel: "Example" });
  await act(async () => {
    button().props.onPress();
  });
  expect(read).toHaveBeenCalledTimes(1);
  const signal = read.mock.calls[0][0];
  await act(async () => {
    button().props.onPress();
    resolve("old result");
  });
  expect(signal.aborted).toBe(true);
  expect(JSON.stringify(tree.toJSON())).not.toContain("old result");
  await act(async () => {
    tree.unmount();
  });
});
