/** AgentMessageKind wire values, including an unknown future value. */
export const agentMailFixture = [
  { name: "ordinary mail", kind: 1, threadId: "child", expected: true },
  { name: "completion", kind: 2, threadId: "child", expected: true },
  { name: "cancelled", kind: 3, threadId: "child", expected: false },
  { name: "failed", kind: 4, threadId: "child", expected: false },
  { name: "wait result", kind: 7, threadId: "child", expected: false },
  { name: "future kind", kind: 99, threadId: "child", expected: true },
  { name: "missing thread", kind: 1, threadId: "", expected: false },
  { name: "warning", kind: 1, threadId: "child", warning: true, expected: false },
  { name: "attachment", kind: 1, threadId: "child", attachment: true, expected: false },
] as const;
