import { beforeEach, expect, it, jest } from "@jest/globals";
import { useEffect, useState, type ReactNode } from "react";
import { Platform, StyleSheet, TextInput, View } from "react-native";
import { act, create } from "react-test-renderer";
import { TabShell } from "../src/shell/tab-shell";

let mockSize = { width: 466, height: 678 };
const mockMounted = jest.fn();
const mockUnmounted = jest.fn();
const mockHidden = jest.fn<(hidden: boolean) => void>();

// Stands in for the chat inside the Agents tab: a draft, and a stream opened on mount.
function MockAgents() {
  const [draft, setDraft] = useState("");
  useEffect(() => {
    mockMounted();
    return () => {
      mockUnmounted();
    };
  }, []);
  return <TextInput testID="composer" value={draft} onChangeText={setDraft} />;
}

jest.mock("expo-device", () => ({ isDevice: true, modelId: "iPhone19,4" }));
jest.mock("react-native/Libraries/Utilities/useWindowDimensions", () => ({
  default: () => mockSize,
}));
jest.mock("expo-router", () => ({
  usePathname: () => "/c/chat-1",
  useRouter: () => ({ navigate: jest.fn() }),
}));
jest.mock("expo-router/native-tabs", () => {
  const Trigger = Object.assign(() => null, { Icon: () => null, Label: () => null });
  const NativeTabs = Object.assign(
    ({ hidden }: { hidden: boolean; children: ReactNode }) => {
      mockHidden(hidden);
      return <MockAgents />;
    },
    { Trigger },
  );
  return { NativeTabs };
});
jest.mock("expo-glass-effect", () => ({
  GlassView: "GlassView",
  isLiquidGlassAvailable: () => true,
}));

beforeEach(() => {
  mockSize = { width: 466, height: 678 };
});

it("keeps the chat mounted while folding and turning between the system tabs and the rail", async () => {
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<TabShell />);
  });
  const composer = () => tree.root.findByProps({ testID: "composer" });
  const rail = () => tree.root.findAll((node) => node.props.testID === "side-rail").length > 0;
  await act(async () => composer().props.onChangeText("unsent draft"));

  const postures = [
    { width: 466, height: 678, ownRail: false }, // cover
    { width: 669, height: 951, ownRail: true }, // unfolded, upright
    { width: 951, height: 669, ownRail: false }, // unfolded, landscape
    { width: 669, height: 951, ownRail: true },
    { width: 678, height: 466, ownRail: false }, // cover, turned
  ];
  for (const { width, height, ownRail } of postures) {
    mockSize = { width, height };
    await act(async () => tree.update(<TabShell />));
    expect([width, height, rail()]).toEqual([width, height, ownRail]);
    // The system bar gives way only where the rail takes its place.
    expect(mockHidden).toHaveBeenLastCalledWith(ownRail);
    expect(composer().props.value).toBe("unsent draft");
  }
  expect(mockMounted).toHaveBeenCalledTimes(1);
  expect(mockUnmounted).not.toHaveBeenCalled();
  await act(async () => tree.unmount());
});

it("announces the rail's tabs by their full names and the selected one", async () => {
  mockSize = { width: 669, height: 951 };
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<TabShell />);
  });
  const items = tree.root
    .findAll((node) => !!node.props.onPress && !!node.props.accessibilityLargeContentTitle)
    .filter((node, index, all) => all.findIndex((other) => other.props === node.props) === index);
  const seen = new Map(
    items.map((node) => [
      node.props.accessibilityLabel,
      [node.props.accessibilityLargeContentTitle, node.props.accessibilityState.selected],
    ]),
  );
  expect([...seen]).toEqual([
    ["Agents", ["Agents", true]],
    ["Observability", ["Observe", false]],
    ["Insights", ["Insights", false]],
    ["More", ["More", false]],
  ]);
  await act(async () => tree.unmount());
});

it("starts the web build's screens under its floating tab bar, and no others", async () => {
  const paddingTop = async () => {
    let tree!: ReturnType<typeof create>;
    await act(async () => {
      tree = create(<TabShell />);
    });
    // The view right around the tabs; the root is the one above it.
    const around = tree.root.findAll(
      (node) => node.type === View && node.findAllByType(MockAgents).length > 0,
    );
    const value = StyleSheet.flatten(around.at(-1)!.props.style).paddingTop;
    await act(async () => tree.unmount());
    return value;
  };
  expect(await paddingTop()).toBeUndefined();
  const os = jest.replaceProperty(Platform, "OS", "web");
  expect(await paddingTop()).toBe(72);
  os.restore();
});
