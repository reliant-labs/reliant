import { TAB_SHELL } from "../../src/shell/flag";
import { PersistentWorkspace } from "../../src/shell/persistent-workspace";
import { TabShell } from "../../src/shell/tab-shell";

// Without the shell this layout is the workspace itself; with it, Agents is one
// of four tabs and the workspace lives in (agents)/(home).
export default function WorkspaceLayout() {
  return TAB_SHELL ? <TabShell /> : <PersistentWorkspace />;
}
