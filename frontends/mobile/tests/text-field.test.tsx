import { afterEach, expect, it, jest } from "@jest/globals";
import { Platform, StyleSheet, TextInput, View } from "react-native";
import { act, create, type ReactTestRenderer } from "react-test-renderer";

import { TextField } from "../src/components/text-field";

let mockGlass = true;
let mockScheme: "light" | "dark" = "light";
jest.mock("expo-glass-effect", () => ({
  GlassView: "GlassView",
  isLiquidGlassAvailable: () => mockGlass,
}));
jest.mock("expo-router", () => ({
  Color: {
    android: {
      dynamic: {
        get surfaceContainerHigh() {
          return `material-${mockScheme}`;
        },
      },
    },
  },
}));
jest.mock("react-native/Libraries/Utilities/useColorScheme", () => ({
  __esModule: true,
  default: () => mockScheme,
}));

let tree: ReactTestRenderer;
const open = (props = {}) =>
  act(() => {
    tree = create(<TextField accessibilityLabel="Name" {...props} />);
  });
const glass = () => tree.root.findAll((node) => (node.type as unknown) === "GlassView");
const backgrounds = () =>
  tree.root
    .findAllByType(View)
    .map((node) => StyleSheet.flatten(node.props.style)?.backgroundColor)
    .filter(Boolean);

afterEach(() => {
  act(() => tree.unmount());
  jest.restoreAllMocks();
  mockGlass = true;
  mockScheme = "light";
});

it("types on the system's glass on iOS, with nothing painted over it", () => {
  open();
  expect(glass()).toHaveLength(1);
  expect(glass()[0].findAllByType(TextInput)).toHaveLength(1);
  expect(backgrounds()).toEqual([]);
});

it("keeps a visible field on an iPhone without glass", () => {
  mockGlass = false;
  open();
  expect(glass()).toHaveLength(0);
  expect(backgrounds()).toHaveLength(1);
});

it("uses the phone's Material color on Android, and follows its theme", () => {
  jest.replaceProperty(Platform, "OS", "android");
  open();
  expect(glass()).toHaveLength(0);
  expect(backgrounds()).toEqual(["material-light"]);
  mockScheme = "dark";
  act(() => tree.update(<TextField accessibilityLabel="Name" />));
  expect(backgrounds()).toEqual(["material-dark"]);
});
