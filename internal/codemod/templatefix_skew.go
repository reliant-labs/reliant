package codemod

import (
	"bytes"
	_ "embed"
	"regexp"
	"strings"

	"github.com/reliant-labs/forge/internal/templates"
)

// templatefix_skew.go — the version-skew update prompt in the frontend files
// a project owns.
//
// The web runtime announces a release the tab did not load (the frontend's
// skew.reload = "prompt") as an "update available" toast with a Reload
// action, which RuntimeShell hands the app's toast renderer. Two owned files
// stood between that and a user seeing it:
//
//   - the Vite SPA scaffold's src/providers.tsx mounted no RuntimeShell, so
//     the announcement (and every toast:show event, mutation errors among
//     them) reached no toast host;
//   - the library's toast_notification.tsx, installed into every web
//     frontend, rendered no action, and auto-dismissed every toast after 5s.
//
// Both are the project's from birth, so these fixes carry the new shape to
// projects scaffolded before it.

//go:embed oldshapes/vite-providers.v1.tsx.txt
var viteProvidersV1 []byte

const viteProvidersTemplate = "vite-spa/src/providers.tsx"

func init() {
	registerTemplateFix(templateFix{
		name:    "vite-runtime-shell",
		version: "v1.40.0",
		short:   "Mount RuntimeShell in a Vite SPA's src/providers.tsx, so the update-available prompt and toast:show events reach a toast host",
		long: `Mount the forge web runtime's RuntimeShell in a Vite SPA's src/providers.tsx.

The Next.js scaffold has always mounted RuntimeShell (session, error boundary,
toast host); the Vite scaffold mounted none. Its toast:show events — the
mutation-error toasts query-client.ts emits — and the runtime's "a new version
of this app is available" prompt (Frontend.skew.reload = "prompt") therefore
reached no toast host and showed nothing.

A providers.tsx still as scaffolded is replaced by today's. One that was
edited but still mounts <RouterProvider router={router} /> once gets the
RuntimeLayer component (auth state, the event bus subscription and the
ToastNotification renderer, as the scaffold writes it) wrapped around that
RouterProvider, with its imports added after the file's own. Anything else is
listed, with the edit to make.`,
		candidates: globCandidates("frontends/*/src/providers.tsx"),
		ready:      templateContains(templates.FrontendTemplates(), viteProvidersTemplate, "<RuntimeShell"),
		rewrite:    rewriteViteRuntimeShell,
	})
	registerTemplateFix(templateFix{
		name:    "toast-action-button",
		version: "v1.40.0",
		short:   "Render a toast's action (the update-available Reload button) in the scaffolded ToastNotification, and keep such a toast until it is used",
		long: `Render toast.action in src/components/ui/toast_notification.tsx.

The runtime's update-available toast (and any RuntimeToastPayload) may carry
one action, { label, onClick }: "Reload" when the backend runs a release the
tab did not load. The library's ToastNotification rendered no action and
dismissed every toast after 5 seconds, so the prompt said "Reload the page"
with no button and vanished before most people read it.

This adds the ToastAction type and action field, a button beside the message
that runs the action and dismisses the toast, and makes a toast with an action
wait for the user unless it names a duration. A component edited past the
library's shape is listed, with the edit to make.`,
		candidates: globCandidates(
			"frontends/*/src/components/ui/toast_notification.tsx",
			"packages/*/src/components/ui/toast_notification.tsx",
		),
		rewrite: rewriteToastActionButton,
	})
}

// runtimeLayerDoc opens the RuntimeLayer component in the Vite template.
const runtimeLayerDoc = "/**\n * Mounts the forge frontend runtime shell"

// runtimeLayerImports are the imports RuntimeLayer needs, as the template
// writes them.
var runtimeLayerImports = []string{
	`import { RuntimeShell } from "@reliantlabs/forge-web-runtime";`,
	`import { useCallback } from "react";`,
	`import { useMemo } from "react";`,
	`import ToastNotification from "@/components/ui/toast_notification";`,
	`import { useAuth } from "@/lib/auth/use-auth";`,
	`import { useEventBus } from "@/lib/use-event";`,
	`import type { ToastEvent } from "@/lib/events";`,
	`import type { RuntimeToastHostProps, RuntimeToastSink } from "@reliantlabs/forge-web-runtime";`,
	`import type { ReactNode } from "react";`,
}

func rewriteViteRuntimeShell(_ string, src []byte) (out []byte, note, next string) {
	const routerProvider = "<RouterProvider router={router} />"
	const manual = "mount RuntimeShell around the app (copy RuntimeLayer from a new Vite scaffold's src/providers.tsx; " +
		"`forge skill load frontend-runtime/shell`) so the update-available prompt and toast:show events show"
	if bytes.Contains(src, []byte("RuntimeShell")) || !bytes.Contains(src, []byte("RouterProvider")) {
		return nil, "", ""
	}
	tmpl, err := templates.FrontendTemplates().Get(viteProvidersTemplate)
	if err != nil {
		return nil, "", ""
	}
	if bytes.Equal(src, viteProvidersV1) {
		return tmpl, "mounted RuntimeShell (session, error boundary, toast host with the update-available prompt)", ""
	}
	i := bytes.Index(tmpl, []byte(runtimeLayerDoc))
	if i < 0 || bytes.Count(src, []byte(routerProvider)) != 1 || bytes.Contains(src, []byte("RuntimeLayer")) {
		return nil, "", manual
	}
	s := string(src)
	// Wrap the RouterProvider in RuntimeLayer, at its own indentation.
	at := strings.Index(s, routerProvider)
	lineStart := strings.LastIndex(s[:at], "\n") + 1
	indent := s[lineStart:at]
	if strings.TrimSpace(indent) != "" {
		return nil, "", manual
	}
	lineEnd := at + len(routerProvider)
	s = s[:lineStart] +
		indent + "<RuntimeLayer>\n" +
		indent + "  " + routerProvider + "\n" +
		indent + "</RuntimeLayer>" + s[lineEnd:]
	// Only add imports whose bindings are absent. For an unfamiliar import
	// shape (grouping, aliases, type-only imports, etc.) leave the file alone
	// rather than risking a duplicate binding or using one from another module.
	// Remove known imports before checking identifiers; references in the rest
	// of the file deliberately also make us conservative.
	unknown := string(src)
	for _, imp := range runtimeLayerImports {
		unknown = strings.ReplaceAll(unknown, imp, "")
	}
	var missing []string
	for _, imp := range runtimeLayerImports {
		if !strings.Contains(s, imp) {
			clause, _, _ := strings.Cut(imp, " from ")
			for _, binding := range regexp.MustCompile(`[A-Za-z_$][A-Za-z0-9_$]*`).FindAllString(clause, -1) {
				if binding == "import" || binding == "type" {
					continue
				}
				if regexp.MustCompile(`\b` + regexp.QuoteMeta(binding) + `\b`).MatchString(unknown) {
					return nil, "", manual
				}
			}
			missing = append(missing, imp)
		}
	}
	if len(missing) > 0 {
		end := importsEnd(s)
		s = s[:end] + strings.Join(missing, "\n") + "\n" + s[end:]
	}
	s = strings.TrimRight(s, "\n") + "\n\n" + string(tmpl[i:])
	return []byte(s), "mounted RuntimeShell around the RouterProvider (RuntimeLayer, as the scaffold writes it)", ""
}

// importsEnd is the offset just past the last top-level import statement
// that precedes the file's first other statement, or 0 when it has none.
func importsEnd(s string) int {
	end, off := 0, 0
	inImport := false
	for _, line := range strings.SplitAfter(s, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case inImport:
			if strings.HasSuffix(trimmed, ";") {
				inImport, end = false, off+len(line)
			}
		case strings.HasPrefix(line, "import "):
			if strings.HasSuffix(trimmed, ";") {
				end = off + len(line)
			} else {
				inImport = true
			}
		case trimmed == "" || strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, `"use `):
		default:
			return end
		}
		off += len(line)
	}
	return end
}

// The toast_notification.tsx edits, each an exact replacement of the shape
// the component library shipped before the action.
var toastActionEdits = []struct{ old, new string }{
	{
		old: ` *   emit("toast:show", { message: "Saved!", variant: "success" });
 */`,
		new: ` *   emit("toast:show", { message: "Saved!", variant: "success" });
 *
 * A toast may offer one action, a button beside its message (the runtime's
 * "update available" toast offers Reload). A toast with an action waits for
 * the user — it is not auto-dismissed unless it names a duration.
 */`,
	},
	{
		old: `interface Toast {
  id: string;
  message: string;
  variant?: ToastVariant;
  duration?: number;
}`,
		new: `interface ToastAction {
  label: string;
  onClick: () => void;
}

interface Toast {
  id: string;
  message: string;
  variant?: ToastVariant;
  duration?: number;
  action?: ToastAction;
}`,
	},
	{
		old: `  const config = variantConfig[variant];

  useEffect(() => {
    requestAnimationFrame(() => setVisible(true));
    const timer = setTimeout(() => onDismiss(toast.id), toast.duration ?? 5000);
    return () => clearTimeout(timer);
  }, [toast.id, toast.duration, onDismiss]);
`,
		new: `  const config = variantConfig[variant];
  const action = toast.action;
  // A toast that offers an action waits for the user unless it names a duration.
  const persistent = action !== undefined && toast.duration === undefined;

  useEffect(() => {
    requestAnimationFrame(() => setVisible(true));
    if (persistent) return undefined;
    const timer = setTimeout(() => onDismiss(toast.id), toast.duration ?? 5000);
    return () => clearTimeout(timer);
  }, [toast.id, toast.duration, persistent, onDismiss]);
`,
	},
	{
		old: `      <p className="flex-1 text-sm text-ink">{toast.message}</p>
`,
		new: `      <p className="flex-1 text-sm text-ink">{toast.message}</p>
      {action ? (
        <button
          type="button"
          onClick={() => {
            action.onClick();
            onDismiss(toast.id);
          }}
          className="flex-shrink-0 rounded-sm text-sm font-semibold text-accent hover:underline focus-visible:ring-2 focus-visible:ring-accent focus-visible:outline-none"
        >
          {action.label}
        </button>
      ) : null}
`,
	},
}

func rewriteToastActionButton(_ string, src []byte) (out []byte, note, next string) {
	const manual = "render toast.action ({ label, onClick }) as a button beside the message, and do not auto-dismiss a toast " +
		"that has one (copy them from a new scaffold's src/components/ui/toast_notification.tsx)"
	s := string(src)
	if !strings.Contains(s, "function ToastItem") || strings.Contains(s, "toast.action") {
		return nil, "", ""
	}
	for _, e := range toastActionEdits[1:] {
		if strings.Count(s, e.old) != 1 {
			return nil, "", manual
		}
	}
	for _, e := range toastActionEdits {
		s = strings.Replace(s, e.old, e.new, 1)
	}
	return []byte(s), "renders a toast's action (the update-available Reload button) and keeps such a toast until it is used", ""
}
