import { expect, it, jest } from "@jest/globals";
import { act, create } from "react-test-renderer";
import { Text } from "react-native";
import { WorkActivityFold, WorkActivityRow, workIsLive } from "../src/components/work-activity";

const work = {
  id: "turn",
  tools: [
    { id: "tool", name: "shell", status: "running" },
    { id: "read", name: "view", status: "completed" },
  ],
  agents: [{ id: "agent", name: "Researcher", status: "completed" }],
};

it("renders semantic counts, a safe live step, and expands inline", async () => {
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<WorkActivityFold work={work} />);
  });
  const button = tree.root.findByProps({
    accessibilityLabel: "Running, 1 file read · 1 command",
  });
  expect(button.props.accessibilityState.expanded).toBe(false);
  expect(tree.root.findAllByType(Text).some((node) => node.props.children === "Researcher")).toBe(
    false,
  );
  act(() => button.props.onPress());
  expect(
    tree.root.findByProps({ accessibilityLabel: "Running, 1 file read · 1 command" })
      .props.accessibilityState.expanded,
  ).toBe(true);
  expect(tree.root.findAllByType(Text).some((node) => node.props.children === "Researcher")).toBe(
    true,
  );
  act(() => tree.unmount());
});

it("uses the running step's live label, then the latest terminal label between calls", async () => {
  const steps = [
    { id: "a", name: "read", status: "running", label: "Read src/a.ts", liveLabel: "Reading src/a.ts" },
    { id: "b", name: "edit", status: "completed", label: "Edited src/b.ts", liveLabel: "Editing src/b.ts" },
  ];
  let tree!: ReturnType<typeof create>;
  await act(async () => { tree = create(<WorkActivityRow work={{ id: "turn", tools: steps, agents: [] }} isLive onPress={() => {}} />); });
  expect(tree.root.findByProps({ accessibilityLabel: "Reading src/a.ts, 1 file read · 1 file edited" })).toBeTruthy();
  act(() => tree.update(<WorkActivityRow work={{ id: "turn", tools: steps.map((step) => ({ ...step, status: "completed" })), agents: [] }} isLive onPress={() => {}} />));
  expect(tree.root.findByProps({ accessibilityLabel: "Edited src/b.ts, 1 file read · 1 file edited" })).toBeTruthy();
  act(() => tree.unmount());
});

it("shows completed timing and failure without inventing a duration", async () => {
  let tree!: ReturnType<typeof create>;
  const failed = {
    ...work,
    tools: [{ id: "x", name: "edit", status: "failed" }],
    agents: [],
    startedAt: "2026-01-01T00:00:00Z",
    completedAt: "2026-01-01T00:01:05Z",
  };
  await act(async () => {
    tree = create(<WorkActivityRow work={failed} isLive={false} onPress={() => {}} />);
  });
  expect(
    tree.root.findByProps({
      accessibilityLabel: "Activity, 1 file edited, 1 failed step, elapsed 1:05",
    }),
  ).toBeTruthy();
  act(() =>
    tree.update(
      <WorkActivityRow
        work={{ ...failed, completedAt: undefined }}
        isLive={false}
        onPress={() => {}}
      />,
    ),
  );
  expect(
    tree.root.findByProps({ accessibilityLabel: "Activity, 1 file edited, 1 failed step" }),
  ).toBeTruthy();
  act(() => tree.unmount());
});

it("loads only the opened tool, showing plain input and truncated result", async () => {
  const fetchBodies = jest.fn(async (_ids: string[], _options?: { signal?: AbortSignal }) => ({
    bodies: {
      in: { blockId: "in", input: "<input>" },
      out: { blockId: "out", content: "synthetic output", truncated: true },
    },
    notFound: [],
  }));
  const detailed = {
    ...work,
    tools: [
      {
        ...work.tools[0],
        detail: { inputBlockId: "in", resultBlockId: "out", inputElided: true, outputElided: true },
      },
    ],
  };
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<WorkActivityFold work={detailed} fetchBodies={fetchBodies} />);
  });
  await act(async () => {
    tree.root.findByProps({ accessibilityHint: "Show activity details" }).props.onPress();
  });
  expect(fetchBodies).not.toHaveBeenCalled();
  await act(async () => {
    tree.root.findByProps({ accessibilityLabel: "shell details" }).props.onPress();
  });
  expect(fetchBodies).toHaveBeenCalledTimes(1);
  expect(fetchBodies.mock.calls[0][0]).toEqual(["in", "out"]);
  const texts = tree.root.findAllByType(Text).map((node) => node.props.children);
  expect(texts).toContain("<input>");
  expect(texts).toContain("synthetic output");
  expect(texts).toContain("Result truncated");
  act(() => tree.unmount());
});

it("formats JSON tool bodies but preserves truncated JSON and plain logs", async () => {
  const fetchBodies = jest.fn(async () => ({ bodies: {}, notFound: [] }));
  const detailed = {
    ...work,
    tools: [
      {
        ...work.tools[0],
        detail: {
          input: '{"a":[1,2]}',
          output: '{"id":9007199254740993,"text":"line\\nnext,{}","text":"\\u0061"}',
        },
      },
      {
        ...work.tools[1],
        detail: { input: "[invalid log\nnext", output: '{"partial":true}', outputTruncated: true },
      },
    ],
  };
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<WorkActivityFold work={detailed} fetchBodies={fetchBodies} />);
  });
  act(() => tree.root.findByProps({ accessibilityHint: "Show activity details" }).props.onPress());
  act(() => tree.root.findByProps({ accessibilityLabel: "shell details" }).props.onPress());
  act(() => tree.root.findByProps({ accessibilityLabel: "view details" }).props.onPress());
  const texts = tree.root.findAllByType(Text).map((node) => node.props.children);
  expect(texts).toContain('{\n  "a": [\n    1,\n    2\n  ]\n}');
  expect(texts).toContain(
    '{\n  "id": 9007199254740993,\n  "text": "line\\nnext,{}",\n  "text": "\\u0061"\n}',
  );
  expect(texts).toContain("[invalid log\nnext");
  expect(texts).toContain('{"partial":true}');
  expect(texts).toContain("Result truncated");
  act(() => tree.unmount());
});

it("reports failed body reads and retries only on request", async () => {
  const fetchBodies = jest.fn(
    async (
      _ids: string[],
      _options?: { signal?: AbortSignal },
    ): Promise<{
      bodies: Record<string, { blockId: string; input?: string }>;
      notFound: string[];
    }> => {
      throw new Error("synthetic failure");
    },
  );
  const detailed = {
    ...work,
    tools: [{ ...work.tools[0], detail: { inputBlockId: "in", inputElided: true } }],
  };
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<WorkActivityFold work={detailed} fetchBodies={fetchBodies} />);
  });
  await act(async () => {
    tree.root.findByProps({ accessibilityHint: "Show activity details" }).props.onPress();
  });
  await act(async () => {
    tree.root.findByProps({ accessibilityLabel: "shell details" }).props.onPress();
  });
  expect(tree.root.findAllByType(Text).map((node) => node.props.children)).toContain(
    "Could not load tool details. Tap to retry.",
  );
  await act(async () => {
    tree.root
      .findAllByProps({ accessibilityRole: "button" })
      .find(
        (node) =>
          node.props.children?.props?.children === "Could not load tool details. Tap to retry.",
      )!
      .props.onPress();
  });
  expect(fetchBodies).toHaveBeenCalledTimes(2);
  act(() => tree.unmount());
});

it("drops late bodies on close and detail block identity changes", async () => {
  type Response = {
    bodies: Record<string, { blockId: string; input?: string }>;
    notFound: string[];
  };
  const pending: { resolve: (value: Response) => void; signal?: AbortSignal }[] = [];
  const fetchBodies = jest.fn(
    (_ids: string[], options?: { signal?: AbortSignal }) =>
      new Promise<Response>((resolve) => {
        pending.push({ resolve, signal: options?.signal });
      }),
  );
  const fold = (resultBlockId: string, output: string) => (
    <WorkActivityFold
      work={{
        ...work,
        tools: [
          {
            ...work.tools[0],
            detail: { inputBlockId: "in", inputElided: true, resultBlockId, output },
          },
        ],
      }}
      fetchBodies={fetchBodies}
    />
  );
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(fold("out", "first inline preview"));
  });
  const texts = () => tree.root.findAllByType(Text).map((node) => node.props.children);
  const toggleTool = () =>
    tree.root.findByProps({ accessibilityLabel: "shell details" }).props.onPress();
  act(() => tree.root.findByProps({ accessibilityHint: "Show activity details" }).props.onPress());
  act(toggleTool);
  expect(pending).toHaveLength(1);

  // Updating inline content for the same block doesn't close the preview or
  // issue a different request.
  act(() => tree.update(fold("out", "updated inline preview")));
  expect(texts()).toContain("updated inline preview");
  expect(texts()).not.toContain("first inline preview");
  expect(pending).toHaveLength(1);
  expect(pending[0].signal?.aborted).toBe(false);

  // A replacement result block resets hydration even if it is inline and
  // the requested input ID is unchanged.
  act(() => tree.update(fold("new-out", "updated inline preview")));
  expect(pending[0].signal?.aborted).toBe(true);
  expect(texts()).not.toContain("updated inline preview");
  act(toggleTool);
  expect(pending).toHaveLength(2);
  expect(texts()).toContain("updated inline preview");
  await act(async () =>
    pending[0].resolve({ bodies: { in: { blockId: "in", input: "old secret" } }, notFound: [] }),
  );
  expect(texts()).not.toContain("old secret");
  expect(texts()).toContain("Loading tool details…");
  act(() => tree.root.findByProps({ accessibilityHint: "Hide activity details" }).props.onPress());
  expect(pending[1].signal?.aborted).toBe(true);
  await act(async () =>
    pending[1].resolve({ bodies: { in: { blockId: "in", input: "late secret" } }, notFound: [] }),
  );
  act(() => tree.unmount());
});

it("validates returned IDs and bounds selectable literal previews", async () => {
  const fetchBodies = jest.fn(async () => ({
    bodies: { in: { blockId: "other", input: "wrong body" }, out: { blockId: "out", content: "x".repeat(11999) + "😀" + "tail" }, extra: { blockId: "extra", content: "extra body" } },
    notFound: [],
  }));
  const detailed = { ...work, tools: [{ ...work.tools[0], detail: { inputBlockId: "in", resultBlockId: "out", inputElided: true, outputElided: true } }] };
  let tree!: ReturnType<typeof create>;
  await act(async () => { tree = create(<WorkActivityFold work={detailed} fetchBodies={fetchBodies} />); });
  act(() => tree.root.findByProps({ accessibilityHint: "Show activity details" }).props.onPress());
  await act(async () => tree.root.findByProps({ accessibilityLabel: "shell details" }).props.onPress());
  const texts = tree.root.findAllByType(Text);
  expect(texts.map((node) => node.props.children)).toContain("Unavailable");
  expect(texts.map((node) => node.props.children)).not.toContain("wrong body");
  expect(texts.map((node) => node.props.children)).not.toContain("extra body");
  expect(texts.find((node) => node.props.children === "x".repeat(11999))?.props.selectable).toBe(true);
  expect(texts.map((node) => node.props.children)).not.toContain("Show full content");
  act(() => tree.unmount());
});

it("orders agent messages between tools and counts them", async () => {
  const reported = {
    ...work,
    reports: [{ id: "report", text: "**Synthetic report**", afterTools: 1 }],
  };
  let tree!: ReturnType<typeof create>;
  await act(async () => {
    tree = create(<WorkActivityFold work={reported} />);
  });
  const trigger = tree.root.findByProps({
    accessibilityLabel: "Running, 1 file read · 1 command · 1 agent message",
  });
  act(() => trigger.props.onPress());
  const rows = tree.root.findAll(
    (node) =>
      node.props.content === "**Synthetic report**" ||
      (node.type === Text && ["shell", "view"].includes(node.props.children)),
  );
  expect(rows.map((node) => node.props.content ?? node.props.children)).toEqual([
    "shell",
    "**Synthetic report**",
    "view",
  ]);
  act(() => tree.unmount());
});

it("derives live state only from active statuses", () => {
  expect(workIsLive(work)).toBe(true);
  expect(workIsLive({ ...work, tools: [{ ...work.tools[0], status: "unknown" }] })).toBe(false);
});
