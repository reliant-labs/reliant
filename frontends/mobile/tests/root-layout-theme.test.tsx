import { expect, it, jest } from "@jest/globals";
import type { ReactNode } from "react";
import { act, create } from "react-test-renderer";
import RootLayout from "../app/_layout";

let mockScheme: "light" | "dark" = "light";
jest.mock("react-native/Libraries/Utilities/useColorScheme", () => ({
  __esModule: true,
  default: () => mockScheme,
}));
jest.mock("expo-router", () => {
  const Stack = Object.assign(({ children }: { children: ReactNode }) => <>{children}</>, {
    Screen: () => null,
  });
  return {
    Stack,
    ThemeProvider: ({ children }: { children: ReactNode }) => <>{children}</>,
    DarkTheme: { dark: true, colors: {} },
    DefaultTheme: { dark: false, colors: {} },
    useRouter: () => ({ replace: jest.fn() }),
    useSegments: () => [],
  };
});
jest.mock("expo-status-bar", () => ({ StatusBar: () => null }));
jest.mock("../src/lib/query-client", () => {
  const { QueryClient } =
    jest.requireActual<typeof import("@tanstack/react-query")>("@tanstack/react-query");
  return { queryClient: new QueryClient() };
});
jest.mock("../src/lib/event-context", () => ({
  EventBusProvider: ({ children }: { children: ReactNode }) => children,
}));
jest.mock("../src/lib/auth/context", () => ({
  AuthContextProvider: ({ children }: { children: ReactNode }) => children,
}));
jest.mock("../src/lib/auth/use-auth", () => ({
  useAuth: () => ({ isLoading: false, isAuthenticated: true }),
}));
jest.mock("../src/lib/query-lifecycle", () => ({ setupQueryLifecycle: () => () => {} }));
jest.mock("../src/lib/notification-routing", () => ({ startNotificationRouting: () => () => {} }));
jest.mock("../src/lib/telemetry", () => ({ initNativeTelemetry: () => {} }));
jest.mock("../src/lib/devlog", () => ({ installNativeDevLogging: () => {} }));

// Without a theme the router styles every native header light, so toolbar
// buttons were light glass with black icons on a dark screen.
it("tells the navigator which appearance to draw native headers in, as it changes", async () => {
  const { ThemeProvider } = jest.requireMock<typeof import("expo-router")>("expo-router");
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<RootLayout />);
  });
  const theme = () => tree.root.findByType(ThemeProvider).props.value;
  expect(theme().dark).toBe(false);
  const light = theme().colors.text;

  mockScheme = "dark";
  await act(async () => tree.update(<RootLayout />));
  expect(theme().dark).toBe(true);
  expect(theme().colors.text).not.toBe(light);
  act(() => tree.unmount());
});
