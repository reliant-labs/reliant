import { beforeEach, expect, it, jest } from "@jest/globals";
import { act, create, type ReactTestRenderer } from "react-test-renderer";
import { Platform, StyleSheet, TextInput, View } from "react-native";
import { AppleAuthenticationButton } from "expo-apple-authentication";
import SignIn from "../app/sign-in";

const mockSignIn = jest.fn<(...args: unknown[]) => Promise<void>>();
let mockPersonMode = true;
let mockReadiness: string | null = null;
let mockInsets = { top: 59, right: 0, bottom: 34, left: 0 };
let mockWidth = 390;
jest.mock("react-native/Libraries/Utilities/useWindowDimensions", () => ({
  default: () => ({ width: mockWidth, height: 680, fontScale: 1, scale: 3 }),
}));
jest.mock("react-native-safe-area-context", () => ({
  useSafeAreaInsets: () => mockInsets,
}));
jest.mock("../src/lib/auth/person", () => ({
  get PERSON_MODE() {
    return mockPersonMode;
  },
}));
jest.mock("../src/lib/auth/use-auth", () => ({
  useAuth: () => ({
    signIn: mockSignIn,
    readiness: mockReadiness,
    refresh: jest.fn(),
    logout: jest.fn(),
  }),
}));

beforeEach(() => {
  mockPersonMode = true;
  mockReadiness = null;
  mockInsets = { top: 59, right: 0, bottom: 34, left: 0 };
  mockWidth = 390;
  mockSignIn.mockReset().mockResolvedValue(undefined);
});

function button(tree: ReactTestRenderer, label: string) {
  const nodes = tree.root.findAll(
    (item) => item.props.accessibilityRole === "button" && typeof item.props.onPress === "function",
  );
  return nodes.find((item) => item.findAll((child) => child.props.children === label).length > 0)!;
}

it("offers first-party choices and submits credentials without retaining the password", async () => {
  let tree!: ReactTestRenderer;
  await act(async () => {
    tree = create(<SignIn />);
  });
  await act(async () => {
    await button(tree, "Sign in with Google").props.onPress();
  });
  expect(mockSignIn).toHaveBeenLastCalledWith({ kind: "oauth", provider: "google" });
  await act(async () => {
    await button(tree, "Sign in with GitHub").props.onPress();
  });
  expect(mockSignIn).toHaveBeenLastCalledWith({ kind: "oauth", provider: "github" });
  const inputs = tree.root.findAllByType(TextInput);
  expect(inputs.map(({ props }) => [props.placeholder, props.accessibilityLabel])).toEqual([
    ["you@example.com", "Email"],
    ["Enter your password", "Password"],
  ]);
  expect(
    tree.root.findAll((node) =>
      [
        "Sign in to Reliant",
        "Pick up where you left off, from your phone.",
        "Use the same account as on web or desktop.",
        "Email",
        "Password",
      ].includes(node.props.children),
    ),
  ).toHaveLength(0);
  expect(inputs[1].props.secureTextEntry).toBe(true);
  expect(button(tree, "Sign in with email").props.disabled).toBe(true);
  const pressReveal = (label: string) =>
    tree.root
      .findAll(
        (node) =>
          node.props.accessibilityLabel === label && typeof node.props.onPress === "function",
      )[0]
      .props.onPress();
  act(() => pressReveal("Show password"));
  expect(tree.root.findAllByType(TextInput)[1].props.secureTextEntry).toBe(false);
  act(() => pressReveal("Hide password"));
  expect(tree.root.findAllByType(TextInput)[1].props.secureTextEntry).toBe(true);
  await act(async () => {
    inputs[0].props.onChangeText(" person@example.com ");
    inputs[1].props.onChangeText("secret");
  });
  await act(async () => {
    await button(tree, "Sign in with email").props.onPress();
  });
  expect(mockSignIn).toHaveBeenLastCalledWith({
    kind: "password",
    email: "person@example.com",
    password: "secret",
  });
  expect(tree.root.findAllByType(TextInput)[1].props.value).toBe("");
  act(() => tree.unmount());
});

it("offers Apple first on iOS and blocks a second press while signing in", async () => {
  let finish!: () => void;
  mockSignIn.mockImplementationOnce(() => new Promise((resolve) => (finish = resolve)));
  let tree!: ReactTestRenderer;
  await act(async () => {
    tree = create(<SignIn />);
  });
  const apple = () => tree.root.findByType(AppleAuthenticationButton);
  await act(async () => apple().props.onPress());
  expect(mockSignIn).toHaveBeenLastCalledWith({ kind: "apple" });
  expect(apple().parent?.props.pointerEvents).toBe("none");
  expect(button(tree, "Sign in with Google").props.disabled).toBe(true);
  await act(async () => apple().props.onPress());
  expect(mockSignIn).toHaveBeenCalledTimes(1);
  await act(async () => finish());
  expect(apple().parent?.props.pointerEvents).toBe("auto");
  act(() => tree.unmount());
});

it("hides the Apple button where there is no native sheet", async () => {
  const os = jest.replaceProperty(Platform, "OS", "android");
  let tree!: ReactTestRenderer;
  try {
    await act(async () => {
      tree = create(<SignIn />);
    });
    expect(tree.root.findAllByType(AppleAuthenticationButton)).toHaveLength(0);
    expect(button(tree, "Sign in with Google")).toBeDefined();
    act(() => tree.unmount());
  } finally {
    os.restore();
  }
});

it("centers the wide sign-in over the display despite a trailing safe-area inset", async () => {
  mockWidth = 950;
  mockInsets = { top: 0, right: 84, bottom: 20, left: 0 };
  let tree!: ReactTestRenderer;
  await act(async () => {
    tree = create(<SignIn />);
  });
  const views = tree.root.findAllByType(View);
  const brand = views.find((view) => view.props.accessibilityLabel === "Reliant");
  expect(StyleSheet.flatten(brand?.props.style).alignSelf).toBe("center");
  const padded = views
    .map((view) => StyleSheet.flatten(view.props.style))
    .filter((style) => style?.paddingHorizontal === 108);
  expect(padded).toHaveLength(2);
  expect(padded.every((style) => style.paddingLeft == null && style.paddingRight == null)).toBe(
    true,
  );
  act(() => tree.unmount());
});

it("keeps the browser handoff for other modes", async () => {
  mockPersonMode = false;
  let tree!: ReactTestRenderer;
  await act(async () => {
    tree = create(<SignIn />);
  });
  expect(tree.root.findAllByType(TextInput)).toHaveLength(0);
  await act(async () => {
    await button(tree, "Continue").props.onPress();
  });
  expect(mockSignIn).toHaveBeenCalledWith(undefined);
  act(() => tree.unmount());
});

it("keeps the readiness gate ahead of sign-in choices", async () => {
  mockReadiness = "incomplete";
  let tree!: ReactTestRenderer;
  await act(async () => {
    tree = create(<SignIn />);
  });
  expect(button(tree, "Finish setup on web")).toBeDefined();
  expect(tree.root.findAllByType(TextInput)).toHaveLength(0);
  expect(mockSignIn).not.toHaveBeenCalled();
  act(() => tree.unmount());
});
