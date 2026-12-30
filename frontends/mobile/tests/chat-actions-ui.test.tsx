import { expect, it, jest } from "@jest/globals";
import { act, create } from "react-test-renderer";
import { Linking } from "react-native";
import { ChatActions } from "../src/components/chat-actions";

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
