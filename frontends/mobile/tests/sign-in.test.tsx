import { beforeEach, expect, it, jest } from "@jest/globals";
import { act, create, type ReactTestRenderer } from "react-test-renderer";
import { TextInput } from "react-native";
import SignIn from "../app/sign-in";

const mockSignIn = jest.fn<(...args: unknown[]) => Promise<void>>();
let mockPersonMode = true;
let mockReadiness: string | null = null;
jest.mock("react-native-safe-area-context", () => ({
  useSafeAreaInsets: () => ({ top: 59, right: 0, bottom: 34, left: 0 }),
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
    await button(tree, "Continue with Google").props.onPress();
  });
  expect(mockSignIn).toHaveBeenLastCalledWith({ kind: "oauth", provider: "google" });
  await act(async () => {
    await button(tree, "Continue with GitHub").props.onPress();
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
