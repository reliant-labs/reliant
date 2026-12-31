import { expect, it, jest } from "@jest/globals";
import { act, create } from "react-test-renderer";
import { Linking, TextInput } from "react-native";
import { ChatSheet } from "../src/components/chat-sheet";
import { ChatActions } from "../src/components/chat-actions";

jest.mock("react-native-safe-area-context", () => ({
  SafeAreaProvider: ({ children }: { children: React.ReactNode }) => children,
  SafeAreaView: ({ children }: { children: React.ReactNode }) => children,
}));

const mockResolve = jest.fn<(...args: any[]) => Promise<unknown>>();
jest.mock("../src/gen/reliant/v1/question_pb", () => ({ QuestionService: {} }));
jest.mock("../src/lib/connect", () => ({
  connectClient: () => ({ resolveQuestion: (...args: unknown[]) => mockResolve(...args) }),
}));
jest.mock("../src/lib/theme", () => ({
  usePalette: () => ({
    ink: "black",
    quiet: "gray",
    border: "gray",
    surface: "white",
    action: "blue",
    danger: "red",
  }),
}));

type Props = Parameters<typeof ChatActions>[0];
const question = {
  question_id: "q1",
  status: "pending",
  metadata: JSON.stringify({
    type: "ask_user",
    questions: [{ question: "Pick one", options: [{ label: "Yes" }, { label: "No" }] }],
  }),
};

it("submits the selected answer through the question RPC", async () => {
  mockResolve.mockResolvedValueOnce({ success: false }).mockResolvedValueOnce({ success: true });
  const answered = jest.fn();
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(
      <ChatActions
        chatId="c"
        onQuestionAnswered={answered}
        state={
          {
            pendingQuestions: [question],
            asyncQuestions: [],
            approvals: [],
          } as unknown as Props["state"]
        }
      />,
    );
  });
  await act(async () => {
    tree.root.findAllByProps({ accessibilityRole: "radio" })[0].props.onPress();
  });
  await act(async () => {
    tree.root.findByProps({ accessibilityRole: "button" }).props.onPress();
  });
  expect(mockResolve).toHaveBeenCalledWith({
    questionId: "q1",
    action: "reply",
    responseData: JSON.stringify({ answers: [{ question: "Pick one", selected: ["Yes"] }] }),
  });
  expect(tree.root.findByProps({ accessibilityRole: "alert" })).toBeDefined();
  expect(answered).not.toHaveBeenCalled();
  await act(async () => {
    tree.root.findByProps({ accessibilityRole: "button" }).props.onPress();
  });
  expect(answered).toHaveBeenCalledTimes(1);
  act(() => tree.unmount());
});

it("preserves compact drafts across sheet dismissal and item navigation", async () => {
  mockResolve.mockClear();
  const task = {
    question_id: "task",
    async: true,
    metadata: JSON.stringify({
      type: "ask_user",
      task: true,
      questions: [{ question: "On the **build Mac**" }],
    }),
  };
  const state = {
    pendingQuestions: [question, task],
    asyncQuestions: [],
    approvals: [],
  } as unknown as Props["state"];
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<ChatActions chatId="c" state={state} compact />);
  });
  await act(async () => {
    tree.root
      .findByProps({ accessibilityLabel: "Review pending items: 2 questions" })
      .props.onPress();
  });
  await act(async () => {
    tree.root.findAllByProps({ accessibilityRole: "radio" })[0].props.onPress();
  });
  await act(async () => {
    tree.root.findByProps({ accessibilityLabel: "Next item" }).props.onPress();
  });
  expect(tree.root.findAllByProps({ content: "On the **build Mac**" }).length).toBeGreaterThan(0);
  await act(async () => {
    tree.root.findByType(TextInput).props.onChangeText("working on it");
  });
  await act(async () => {
    tree.root.findByType(ChatSheet).props.onClose();
  });
  expect(mockResolve).not.toHaveBeenCalled();
  await act(async () => {
    tree.root
      .findByProps({ accessibilityLabel: "Review pending items: 2 questions" })
      .props.onPress();
  });
  expect(tree.root.findByType(TextInput).props.value).toBe("working on it");
  await act(async () => {
    tree.root.findByProps({ accessibilityLabel: "Previous item" }).props.onPress();
  });
  expect(
    tree.root.findAllByProps({ accessibilityRole: "radio" })[0].props.accessibilityState.checked,
  ).toBe(true);
  act(() => tree.unmount());
});

it("keeps the same in-flight submission across dismissal and reopening", async () => {
  const answer = Promise.withResolvers<{ success: boolean }>();
  mockResolve.mockClear().mockReturnValueOnce(answer.promise);
  const answered = jest.fn();
  const state = { pendingQuestions: [question], asyncQuestions: [], approvals: [] } as unknown as Props["state"];
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<ChatActions compact chatId="c" state={state} onQuestionAnswered={answered} />);
  });
  const review = () => tree.root.findByProps({ accessibilityLabel: "Review pending items: 1 question" });
  const send = () => tree.root.findByProps({ accessibilityLabel: "Send answer" });
  await act(async () => review().props.onPress());
  await act(async () => tree.root.findAllByProps({ accessibilityRole: "radio" })[0].props.onPress());
  await act(async () => send().props.onPress());
  await act(async () => tree.root.findByType(ChatSheet).props.onClose());
  await act(async () => review().props.onPress());
  expect(send().props.disabled).toBe(true);
  await act(async () => send().props.onPress());
  expect(mockResolve).toHaveBeenCalledTimes(1);
  await act(async () => answer.resolve({ success: true }));
  expect(answered).toHaveBeenCalledTimes(1);
  expect(tree.root.findAllByProps({ accessibilityLabel: "Send answer" })).toHaveLength(0);
  act(() => tree.unmount());
});

it("hands approvals to the browser without deciding them", async () => {
  mockResolve.mockClear();
  const open = jest.spyOn(Linking, "openURL").mockResolvedValueOnce(undefined);
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(
      <ChatActions
        chatId="c"
        webBaseUrl="https://reliant.example"
        state={
          {
            pendingQuestions: [],
            asyncQuestions: [],
            approvals: [{ id: "a", title: "Use secret?", status: "pending", secret_request: {} }],
          } as unknown as Props["state"]
        }
      />,
    );
  });
  await act(async () => {
    tree.root.findByProps({ accessibilityRole: "button" }).props.onPress();
  });
  expect(open).toHaveBeenCalledWith("https://reliant.example/m/chats/c");
  expect(mockResolve).not.toHaveBeenCalled();
  open.mockRestore();
  act(() => tree.unmount());
});
