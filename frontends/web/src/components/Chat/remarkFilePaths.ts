/**
 * remarkFilePaths - file paths written in running markdown text become file
 * links.
 *
 * A path in backticks already was one (MarkdownRenderer's `code`), but the
 * same path written plainly in a sentence, a list item or a table cell stayed
 * text nobody could open: "/home/workspace/.reliant/scratch/<chat>/DECISIONS.md"
 * from an agent's summary had to be copied out by hand.
 *
 * The plugin splits each mdast text node at the paths detectFilePaths finds
 * and replaces each path with an element that reaches the renderer as
 * `<span data-file-path="…">`, which MarkdownRenderer's `span` renders as a
 * FileLink. Text inside a link keeps its own target and is left alone; code
 * never reaches here as text.
 */

import { detectFilePaths } from "../../lib/filePath";

/** The attribute MarkdownRenderer's `span` reads; hast `dataFilePath`. */
export const FILE_PATH_ATTRIBUTE = "data-file-path";

// The slice of mdast this plugin reads and writes. Declared here rather than
// imported: the renderer has no direct dependency on @types/mdast.
interface MdNode {
  type: string;
  value?: string;
  children?: MdNode[];
  data?: Record<string, unknown>;
}

/** Nodes whose text is not prose to scan: a link's text has a target already. */
const SKIP = new Set(["link", "linkReference", "definition", "inlineCode", "code", "html"]);

function pathNode(path: string): MdNode {
  // mdast-util-to-hast turns an unknown node carrying hName/hProperties/
  // hChildren into that element: <span data-file-path={path}>{path}</span>.
  return {
    type: "filePath",
    value: path,
    data: {
      hName: "span",
      hProperties: { dataFilePath: path },
      hChildren: [{ type: "text", value: path }],
    },
  };
}

function splitText(node: MdNode): MdNode[] | null {
  const text = node.value ?? "";
  const found = detectFilePaths(text);
  if (found.length === 0) return null;

  const out: MdNode[] = [];
  let last = 0;
  for (const { start, end, match } of found) {
    if (start < last) continue;
    if (start > last) out.push({ type: "text", value: text.slice(last, start) });
    out.push(pathNode(match));
    last = end;
  }
  if (last < text.length) out.push({ type: "text", value: text.slice(last) });
  return out;
}

function visit(node: MdNode): void {
  const children = node.children;
  if (!children) return;
  for (let i = 0; i < children.length; i++) {
    const child = children[i];
    if (child.type === "text") {
      const replacement = splitText(child);
      if (replacement) {
        children.splice(i, 1, ...replacement);
        i += replacement.length - 1;
      }
    } else if (!SKIP.has(child.type)) {
      visit(child);
    }
  }
}

export function remarkFilePaths() {
  return (tree: MdNode) => {
    visit(tree);
  };
}
