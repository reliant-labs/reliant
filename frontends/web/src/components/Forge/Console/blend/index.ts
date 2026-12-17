// Copyright (c) 2026 Reliant Labs

/**
 * The blended pages' shared parts (dev-docs/design/group-console.md): every
 * console page across several apps shows all of them at once, items tagged
 * with their app, under one environment and one window.
 */

export { AppTag } from "./AppTag";
export { GroupLink, GroupLinks, OneAppLink, OneAppLinks, oneAppTarget, SHELL_SCOPE_KEYS, useOpenOneApp } from "./oneApp";
export {
  BLEND_MAX_APPS,
  BlendHeader,
  BlendNotes,
  blendApps,
  blendEnvOf,
  blendFacts,
  blendTagged,
  envNamesOf,
  envsInBlend,
  useBlendScope,
  type BlendOptions,
  type BlendScope,
  type BlendedApp,
  type BlendedPageProps,
} from "./blendScope";
export { mergeTagged, sameFields, useFanOut, type FanOut, type FanOutOptions, type Tagged } from "./fanOut";
