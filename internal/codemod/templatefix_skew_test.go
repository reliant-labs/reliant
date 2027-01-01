package codemod

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/reliant-labs/forge/internal/templates"
	"github.com/reliant-labs/forge/pkg/components"
)

func viteProvidersNow(t *testing.T) string {
	t.Helper()
	b, err := templates.FrontendTemplates().Get(viteProvidersTemplate)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestViteRuntimeShellRestoresTheTemplate: a providers.tsx still as the
// scaffold wrote it becomes today's template, byte for byte, and a second
// run is a no-op.
func TestViteRuntimeShellRestoresTheTemplate(t *testing.T) {
	dir := t.TempDir()
	const rel = "frontends/web/src/providers.tsx"
	tfWrite(t, dir, rel, string(viteProvidersV1))
	// A Next.js frontend's providers live under src/app and are not touched.
	tfWrite(t, dir, "frontends/admin/src/app/providers.tsx", "export function Providers() {}\n")

	rep := runFix(t, dir, "vite-runtime-shell", true)
	if len(rep.Rewrites) != 1 || len(rep.Next) != 0 {
		t.Fatalf("report = %+v", rep)
	}
	if got := tfRead(t, dir, rel); got != viteProvidersNow(t) {
		t.Fatalf("rewrite is not today's template:\n%s", got)
	}
	if rep := runFix(t, dir, "vite-runtime-shell", true); rep.Changed() {
		t.Fatalf("second run changed something: %+v", rep)
	}
}

// TestViteRuntimeShellWrapsAnEditedStack: an edited stack keeps its edits and
// gains RuntimeLayer around its RouterProvider, with the imports it lacks.
func TestViteRuntimeShellWrapsAnEditedStack(t *testing.T) {
	src := strings.Replace(string(viteProvidersV1),
		`import { queryClient } from "@/lib/query-client";`,
		"import { queryClient } from \"@/lib/query-client\";\nimport { ThemeProvider } from \"@/lib/theme/theme-provider\";\nimport { useMemo } from \"react\";", 1)
	src = strings.Replace(src, "          <RouterProvider router={router} />",
		"          <ThemeProvider>\n            <RouterProvider router={router} />\n          </ThemeProvider>", 1)
	out, note, next := rewriteViteRuntimeShell("frontends/web/src/providers.tsx", []byte(src))
	if out == nil || note == "" || next != "" {
		t.Fatalf("out=%v note=%q next=%q", out != nil, note, next)
	}
	got := string(out)
	for _, want := range []string{
		"<ThemeProvider>\n            <RuntimeLayer>\n              <RouterProvider router={router} />\n            </RuntimeLayer>\n          </ThemeProvider>",
		`import { RuntimeShell } from "@reliantlabs/forge-web-runtime";`,
		`import ToastNotification from "@/components/ui/toast_notification";`,
		"function RuntimeLayer({ children }: { children: ReactNode })",
		"<RuntimeShell auth={runtimeAuth} toast={toast}>",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("rewrite lacks %q:\n%s", want, got)
		}
	}
	// The imports land after the file's own, before its first statement.
	if i, j := strings.Index(got, `import type { ReactNode } from "react";`), strings.Index(got, "// The app's provider stack"); i < 0 || i > j {
		t.Errorf("imports not placed after the file's own:\n%s", got)
	}
	if strings.Count(got[:importsEnd(got)], "useMemo") != 1 ||
		!strings.Contains(got, `import { useCallback } from "react";`) {
		t.Errorf("react bindings missing or duplicated:\n%s", got)
	}
	if again, _, next := rewriteViteRuntimeShell("frontends/web/src/providers.tsx", out); again != nil || next != "" {
		t.Fatalf("not idempotent: next=%q", next)
	}
}

func TestViteRuntimeShellListsUnfamiliarImports(t *testing.T) {
	imports := []string{
		`import { useCallback, useMemo } from "react";`,
		"import {\n  useMemo,\n  useState,\n} from 'react';",
		`import { useMemo as memo } from "react";`,
		`import { memo as useMemo } from "another-module";`,
		`import type { useMemo } from "react";`,
	}
	// Every required binding must be protected, not only React hooks. An
	// unfamiliar spacing is enough to exercise the conservative fallback.
	for _, imp := range runtimeLayerImports[1:] {
		imports = append(imports, strings.Replace(imp, "import ", "import  ", 1))
	}
	for _, imp := range imports {
		t.Run(imp, func(t *testing.T) {
			src := imp + "\n" + string(viteProvidersV1)
			if out, note, next := rewriteViteRuntimeShell("p", []byte(src)); out != nil || note != "" || next == "" {
				t.Fatalf("unfamiliar bindings must require a manual edit: out=%v note=%q next=%q", out != nil, note, next)
			}
		})
	}
}

func TestViteRuntimeShellListsWhatItCannotPlace(t *testing.T) {
	src := strings.Replace(string(viteProvidersV1), "<RouterProvider router={router} />", "<RouterProvider router={router} context={{}} />", 1)
	if out, _, next := rewriteViteRuntimeShell("p", []byte(src)); out != nil || next == "" {
		t.Fatalf("an unplaceable stack must be listed, not rewritten: out=%v next=%q", out != nil, next)
	}
	if out, _, next := rewriteViteRuntimeShell("p", []byte("export const x = 1;\n")); out != nil || next != "" {
		t.Fatalf("a file that is not a router stack is not ours: next=%q", next)
	}
}

func TestImportsEnd(t *testing.T) {
	src := "\"use client\";\n\nimport a from \"a\";\nimport {\n  b,\n} from \"b\";\n\n// note\nexport const c = 1;\nimport late from \"late\";\n"
	if got, want := importsEnd(src), strings.Index(src, "\n\n// note")+1; got != want {
		t.Fatalf("importsEnd = %d, want %d", got, want)
	}
}

// TestToastActionButtonRestoresTheLibrary: the component as the library
// shipped it before the action becomes today's library component exactly.
func TestToastActionButtonRestoresTheLibrary(t *testing.T) {
	old, err := os.ReadFile(filepath.Join("testdata", "skew", "toast-notification.v1.tsx.txt"))
	if err != nil {
		t.Fatal(err)
	}
	now, err := components.NewLibrary().Get("toast_notification")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for _, rel := range []string{"frontends/web/src/components/ui/toast_notification.tsx", "packages/ui-web/src/components/ui/toast_notification.tsx"} {
		tfWrite(t, dir, rel, string(old))
	}
	rep := runFix(t, dir, "toast-action-button", true)
	if len(rep.Rewrites) != 2 || len(rep.Next) != 0 {
		t.Fatalf("report = %+v", rep)
	}
	for _, rel := range []string{"frontends/web/src/components/ui/toast_notification.tsx", "packages/ui-web/src/components/ui/toast_notification.tsx"} {
		if got := tfRead(t, dir, rel); got != now {
			t.Fatalf("%s is not today's library component:\n%s", rel, got)
		}
	}
	if rep := runFix(t, dir, "toast-action-button", true); rep.Changed() {
		t.Fatalf("second run changed something: %+v", rep)
	}
}

func TestToastActionButtonListsAnEditedComponent(t *testing.T) {
	old, err := os.ReadFile(filepath.Join("testdata", "skew", "toast-notification.v1.tsx.txt"))
	if err != nil {
		t.Fatal(err)
	}
	edited := strings.Replace(string(old), "toast.duration ?? 5000", "toast.duration ?? 8000", 1)
	if out, _, next := rewriteToastActionButton("t", []byte(edited)); out != nil || next == "" {
		t.Fatalf("an edited component must be listed, not rewritten: out=%v next=%q", out != nil, next)
	}
}
