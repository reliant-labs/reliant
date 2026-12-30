import { expect, it, jest } from "@jest/globals";
import { Text } from "react-native";
import { act, create } from "react-test-renderer";
import { AttachmentControls } from "../src/components/attachment-controls";
import { ChatActions } from "../src/components/chat-actions";

jest.mock("react-native-safe-area-context", () => ({
  SafeAreaProvider: ({ children }: { children: React.ReactNode }) => children,
  SafeAreaView: ({ children }: { children: React.ReactNode }) => children,
}));
jest.mock("../src/gen/reliant/v1/question_pb", () => ({ QuestionService: {} }));
jest.mock("../src/lib/connect", () => ({ connectClient: () => ({}) }));
jest.mock("../src/lib/theme", () => ({
  usePalette: () => ({
    ink: "black",
    quiet: "gray",
    border: "gray",
    surface: "white",
    action: "blue",
    danger: "red",
    attention: "brown",
    attentionSurface: "beige",
  }),
}));

it("reveals attachment choices only when the compact add control is opened", async () => {
  const pickFiles = jest.fn();
  const state = {
    pickFiles,
    pickPhotos: jest.fn(),
    attachments: [],
    remove: jest.fn(),
  } as unknown as Parameters<typeof AttachmentControls>[0]["state"];
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<AttachmentControls state={state} compact />);
  });
  expect(tree.root.findAllByProps({ accessibilityLabel: "Attach files" })).toHaveLength(0);
  await act(async () => {
    tree.root.findByProps({ accessibilityLabel: "Add attachment" }).props.onPress();
  });
  await act(async () => {
    tree.root.findByProps({ accessibilityLabel: "Attach files" }).props.onPress();
  });
  expect(pickFiles).toHaveBeenCalledTimes(1);
  expect(tree.root.findAllByProps({ accessibilityLabel: "Attach files" })).toHaveLength(0);
  act(() => tree.unmount());
});

it("keeps pending questions compact until review is opened", async () => {
  const state = {
    pendingQuestions: [
      {
        question_id: "q",
        metadata: JSON.stringify({
          type: "ask_user",
          questions: [{ question: "Pick one", options: [{ label: "Yes" }] }],
        }),
      },
    ],
    asyncQuestions: [],
    approvals: [],
  } as unknown as Parameters<typeof ChatActions>[0]["state"];
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<ChatActions chatId="c" state={state} compact />);
  });
  expect(tree.root.findAllByProps({ accessibilityRole: "radio" })).toHaveLength(0);
  await act(async () => {
    tree.root
      .findByProps({ accessibilityLabel: "Review pending items: 1 question" })
      .props.onPress();
  });
  expect(tree.root.findAllByProps({ accessibilityRole: "radio" }).length).toBeGreaterThan(0);
  act(() => tree.unmount());
});

it("offers browser review but no native answers in read-only mode", async () => {
  const state = {
    pendingQuestions: [
      {
        question_id: "q",
        metadata: JSON.stringify({
          type: "ask_user",
          questions: [{ question: "Pick one", options: [{ label: "Yes" }] }],
        }),
      },
    ],
    asyncQuestions: [],
    approvals: [],
  } as unknown as Parameters<typeof ChatActions>[0]["state"];
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(
      <ChatActions chatId="c" state={state} readOnly webBaseUrl="https://reliant.ai" />,
    );
  });
  expect(tree.root.findAllByProps({ accessibilityRole: "radio" })).toHaveLength(0);
  expect(
    tree.root.findAllByType(Text).some((node) => node.props.children === "Open chat in browser"),
  ).toBe(true);
  act(() => tree.unmount());
});

it("opens the chosen Inbox item first when it arrives, without reopening after Hide", async () => {
  type Props = Parameters<typeof ChatActions>[0];
  const empty = {
    pendingQuestions: [],
    asyncQuestions: [],
    approvals: [],
  } as unknown as Props["state"];
  const state = {
    ...empty,
    approvals: [
      { id: "first", title: "First approval", status: "pending" },
      { id: "chosen", title: "Selected approval", status: "pending" },
    ],
  } as Props["state"];
  const review = { focus: { kind: "approval", id: "chosen" } } as const;
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<ChatActions chatId="c" state={empty} compact review={review} />);
  });
  await act(async () => {
    tree.update(<ChatActions chatId="c" state={state} compact review={review} />);
  });
  const button = () =>
    tree.root.findByProps({ accessibilityLabel: "Review pending items: 2 approvals" });
  const titles = tree.root.findAll(
    (node) =>
      node.type === Text && ["First approval", "Selected approval"].includes(node.props.children),
  );
  expect(titles.map((node) => node.props.children)).toEqual(["Selected approval"]);
  expect(button().props.accessibilityState.expanded).toBe(true);
  await act(async () => {
    button().props.onPress();
  });
  await act(async () => {
    tree.update(<ChatActions chatId="c" state={{ ...state }} compact review={review} />);
  });
  expect(button().props.accessibilityState.expanded).toBe(false);
  await act(async () => {
    tree.update(<ChatActions chatId="c" state={state} compact review={{ ...review }} />);
  });
  expect(button().props.accessibilityState.expanded).toBe(true);
  act(() => tree.unmount());
});
