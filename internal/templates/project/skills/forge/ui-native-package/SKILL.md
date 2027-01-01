---
name: ui-native-package
description: The `@<scope>/ui-native` workspace package — what ships, ownership, and choosing StyleSheet, Uniwind, Tamagui, or Unistyles.
---

# UI Native Package

## What this is

`@<scope>/ui-native` is a deliberately small React Native primitive set
that forge scaffolds into `packages/ui-native/` when:

1. The project uses the pnpm-workspaces layout (`pnpm-workspace.yaml` at the root), AND
2. At least one frontend is a React Native app.

It is **not a design system**. It is a thin layer of consistent
primitives so the scaffolded RN app can use named components
(`<Button variant="primary">`) instead of hand-rolling Pressable +
StyleSheet at every screen.

If neither precondition holds the package is never written — projects
that don't have an RN frontend stay clean.

## What ships (10 primitives)

| Primitive | Source | Props |
| --------- | ------ | ----- |
| `Button` | `components/button.tsx` | `variant: primary \| secondary \| outline \| ghost \| danger`, `size: sm \| md \| lg`, `fullWidth`, `isLoading`, `onPress`, `disabled` |
| `Input` | `components/input.tsx` | `inputSize`, `invalid`, `label`, `errorText`, `required`, all TextInput props |
| `Label` | `components/label.tsx` | `required`, all Text props — standalone label for non-Input controls |
| `Card` | `components/card.tsx` | `padding: none \| sm \| md \| lg` — bordered surface with iOS shadow + Android elevation |
| `Stack` | `components/stack.tsx` | `direction`, `gap` (spacing key), `align`, `justify`, `wrap`; also exports `HStack`, `VStack` |
| `Text` | `components/text.tsx` | `size`, `weight: regular \| medium \| semibold \| bold`, `tone: default \| muted \| primary \| destructive` |
| `Spinner` | `components/spinner.tsx` | All ActivityIndicator props; defaults color to active palette's primary |
| `Switch` | `components/switch.tsx` | All RN Switch props; palette-aware track + thumb colors |
| `Pressable` | `components/pressable.tsx` | All Pressable props, plus `pressedOpacity` (default 0.7) |
| `SafeAreaView` | `components/safe-area-view.tsx` | All `react-native-safe-area-context` SafeAreaView props with palette background default |

Plus `tokens.ts` — `colors.light` / `colors.dark`, `spacing` (4/8/12/16/20/24/32/40/48), `radius`, `textSizes`.

## Honest platform differences

| Web library | Native equivalent | Note |
| ----------- | ----------------- | ---- |
| `onClick` | `onPress` | RN convention. Don't fight it. |
| `className` (Tailwind) | `style` (StyleSheet/inline) | Inline objects are fine for primitives. |
| `<button type="submit">` | n/a | RN has no forms-with-action-buttons concept. |
| `disabled: opacity` via CSS | `Pressable` style fn returns opacity | We do this for you in Button + Pressable. |

## What is NOT ported (and why)

These web library components have no `ui-native` equivalent:

- **DataTable, FilterBar, Pagination** — virtualized tables on RN need
  `FlatList` + a real mobile pattern (swipe rows, pull-to-refresh).
  Hand-rolling a `<Table>` primitive on top of `<View>` produces an
  unusable result. Use `FlatList` directly, or install a library that
  understands mobile UX.
- **Sidebar, NavHeader, SidebarLayout** — mobile navigation is tabs +
  stack, not a sidebar. Use `expo-router`'s built-in Tabs / Stack /
  Drawer.
- **Modal, Dialog, ConfirmationDialog** — RN ships a `Modal` component
  but the design-language difference between an iOS action sheet, an
  Android dialog, and a custom bottom sheet is large. Pick one
  per-screen rather than shipping a "one-size-fits-all" Modal.
- **Tabs, DropdownMenu, CommandBar** — same: these are platform-shaped
  controls and the RN ecosystem has dedicated libs (e.g.
  `react-native-tab-view`, native-stack screens).
- **Charts, Diagrams** — Recharts and the bespoke deck/diagram
  components are SVG-DOM. RN has `react-native-svg` but the rendering
  cost on mid-tier Android is enough that you should pick a charting
  library matched to your specific data shape.
- **All marketing components** (hero_section, pricing_table,
  testimonial_cards, …) — these are landing-page shapes, not in-app
  surfaces.

## Ownership

`forge generate` writes every file under `packages/ui-native/` **once**
(write-if-missing). After that, edits survive every regen. Concretely:

| Path | Owner after first write |
| ---- | ----------------------- |
| `packages/ui-native/package.json` | You |
| `packages/ui-native/tsconfig.json` | You |
| `packages/ui-native/src/tokens.ts` | You |
| `packages/ui-native/src/index.ts` | You |
| `packages/ui-native/src/components/*.tsx` | You |
| `packages/ui-native/README.md` | You |

To re-emit a primitive from the embedded forge source (e.g. you want
to revert a local edit to `button.tsx`):

```bash
rm packages/ui-native/src/components/button.tsx
forge generate
```

## Choosing a styling and component approach

The scaffold's StyleSheet primitives are the safe starting point, not a
complete design system. Extend the owned components when that is enough;
share business logic, theme tokens and variant names across web and native
while letting controls follow their platform's interaction patterns. A
shared component library is useful when a team values one implementation
across both platforms enough to accept its constraints; it does not make a
web table or sidebar a good mobile interaction automatically.

### Uniwind or StyleSheet

[Uniwind](https://uniwind.dev/) offers Tailwind-style classes for React
Native, making styling vocabulary more familiar to a team using Tailwind on
the web. It is a styling layer, not a shared component library: keep native
components and test their behavior independently. Forge's current native
primitives use StyleSheet; Uniwind is not the scaffold default. A team can
opt in for its own app, but should validate its exact Expo, React Native,
Metro and Uniwind versions rather than assume a web class works on native.

Before making Uniwind a native default, exercise Button, Input and a dialog
on iOS and Android, in light and dark modes, at the largest text size, with
VoiceOver and TalkBack, custom fonts and images, press and disabled states,
and a release build. Check class coverage too: a historical sample in
[control-plane #6739](https://github.com/reliant-labs/control-plane/issues/6739)
found 7 of 26 classes from Forge's Button were dropped. That sample is not a
claim about current versions. The same investigation identified import
interception and an Expo asset-loading regression as upgrade risks: gate Expo
upgrades on a build that loads an image and font. If validation fails, stay
with StyleSheet and tokens rather than silently shipping lost styles. A
single token source with a web/native drift test is a separate prerequisite
for keeping themes aligned; the scaffold does not promise that alignment.

### Tamagui

[Tamagui](https://tamagui.dev/) is an opt-in worth evaluating when one
component set for web and native is a priority and the team accepts a more
opinionated design and build setup. Forge does not scaffold it. Migration is
not a mechanical search-and-replace: map tokens and variants, integrate its
build configuration, then verify accessibility, platform-specific behavior,
and visual states on both targets. The owned `ui-native` files can be
replaced incrementally as those checks pass.

The comparison recorded in [control-plane #6739](https://github.com/reliant-labs/control-plane/issues/6739)
found a small test page grew from 73 KB to 137 KB gzipped with the tested
Tamagui Tailwind-mode port, and some hover and disabled styles disappeared
without an error. It also recorded dependency and Metro compatibility
problems in the versions tested. These are historical results, not claims
about today's releases: repeat the bundle and compatibility checks against
your actual stack. Forge's recorded reconsideration criteria were current
Tailwind and Expo support, a second regular maintainer, and under roughly
25 KB added on the same page, or demand from several customers; meeting
those criteria is not a substitute for testing the app itself.

[React Native Unistyles](https://www.unistyl.es/) is another option for teams
seeking native theming, responsive breakpoints and variants without adopting
one shared web/native component set. Evaluate its current compatibility and
migration cost for your app rather than assuming it is always smaller.

## See also

- `frontend-workspaces` skill — the workspace layout this package
  lives inside.
- `frontend` skill — single-frontend dev loop.
- `components` skill — the web component library (DOM/Tailwind);
  there is intentionally no overlap with `ui-native`.
