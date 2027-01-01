// The four-tab shell (reliant-labs/control-plane#7187) is a prototype, off
// unless a build selects it.
// forge:lint-disable-next-line forgeconv-frontend-process-env: This is an explicit native build selection.
export const TAB_SHELL = process.env.EXPO_PUBLIC_RELIANT_TAB_SHELL === "true";
