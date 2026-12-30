import { expect, it, jest } from "@jest/globals";
import { act, create } from "react-test-renderer";
import { Linking, Text } from "react-native";
import { AgentMarkdown, safeMarkdownUrl } from "../src/components/agent-markdown";
import { CodeBlock } from "../src/components/code-block";

it("renders native rich text, safe links, lists, tables and fenced code without loading images", async () => {
  const open = jest.spyOn(Linking, "openURL").mockResolvedValue(undefined);
  let renderer!: ReturnType<typeof create>;
  await act(async () => {
    renderer = create(
      <AgentMarkdown
        content={
          "# Title\n\n**bold** and `code` [site](https://example.com) ![alt **text**](https://example.com/image.png)\n\n- one\n- two\n\n| Head | Next |\n| --- | --- |\n| value | two |\n\n```ts\nconst x = 1;\n```"
        }
      />,
    );
  });
  expect(
    renderer.root.findAllByType(Text).some((node) => node.props.accessibilityRole === "header"),
  ).toBe(true);
  const link = renderer.root
    .findAllByType(Text)
    .find((node) => node.props.accessibilityRole === "link")!;
  expect(open).not.toHaveBeenCalled();
  await act(async () => link.props.onPress());
  expect(open).toHaveBeenCalledWith("https://example.com/");
  expect(renderer.root.findByType(CodeBlock).props).toMatchObject({
    content: "const x = 1;\n",
    language: "ts",
  });
  expect(JSON.stringify(renderer.toJSON())).toContain('"fontWeight":"700"');
  expect(JSON.stringify(renderer.toJSON())).toContain("bold");
  open.mockRestore();
});

it("only allows absolute HTTP(S) links without credentials", () => {
  for (const url of [
    "javascript:alert(1)",
    "file:///tmp/x",
    "/relative",
    "https://user:pass@example.com",
  ]) {
    expect(safeMarkdownUrl(url)).toBeUndefined();
  }
  expect(safeMarkdownUrl("https://example.com/path")).toBe("https://example.com/path");
});

it("renders incomplete streaming markdown and updates when completed", async () => {
  let renderer!: ReturnType<typeof create>;
  await act(async () => {
    renderer = create(<AgentMarkdown content="**incomplete" />);
  });
  expect(JSON.stringify(renderer.toJSON())).toContain("**incomplete");
  await act(async () => {
    renderer.update(<AgentMarkdown content="**complete**" />);
  });
  expect(JSON.stringify(renderer.toJSON())).toContain("complete");
  expect(JSON.stringify(renderer.toJSON())).not.toContain("**complete**");
});
