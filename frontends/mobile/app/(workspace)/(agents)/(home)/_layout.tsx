import { Slot } from "expo-router";
import { TAB_SHELL } from "../../../../src/shell/flag";
import { PersistentWorkspace } from "../../../../src/shell/persistent-workspace";

export default function AgentsHomeLayout() {
  return TAB_SHELL ? <PersistentWorkspace /> : <Slot />;
}
