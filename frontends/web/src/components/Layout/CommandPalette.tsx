/**
 * CommandPalette — commands and settings search (Cmd+Shift+P).
 *
 * Rendered by the keyboard host (components/Shortcuts/ShortcutHost), so it
 * opens on every authenticated desktop route, not only in the workspace. That
 * makes its list a claim about the route it opens on: an entry that would do
 * nothing here — a workspace panel with no project, the page you are already
 * on — is not offered, and a workspace action offered from another page says
 * that it opens the workspace. Workspace actions run through the host, which
 * goes there first when it has to.
 */
import { navigation } from "@reliantlabs/app-core/navigation";
import { useState, useRef, useEffect, useCallback } from "react";
import { createPortal } from "react-dom";
import {
  Search,
  Settings,
  Keyboard,
  Info,
  Palette,
  Shield,
  FolderOpen,
  GitBranch,
  Bot,
  Terminal,
  Code,
  CalendarClock,
  Activity,
  Inbox,
  Phone,
  Compass,
  ArrowLeftRight,
  Server,
  CreditCard,
} from "lucide-react";
import { WorkflowsIcon } from "@/components/icons/WorkflowsIcon";
import { useNavigate, useRouterState } from "@tanstack/react-router";
import { cn } from "../../lib/utils";
import { onWorkflowsHref } from "../../lib/workflowsArea";
import { useViewerStore } from "../../store/viewerStore";
import { useProjectStore } from "../../store/projectStore";
import { focusChatInput } from "../../hooks/useFocusManager";
import { useShortcutHost } from "../../hooks/useShortcutHost";
import type { SettingsSection } from "../../routeSchemas";
import { showDeveloperSettings } from "../../lib/developerSettings";
import { useTourNavigation } from "../Onboarding/useTourNavigation";
import { availableJourneys } from "../Onboarding/journeys/registry";
import { inboxPath, phonePath, runsPath, sandboxesPath, settingsPath, usageBillingPath, workflowsPath } from "@/lib/paths";
import { orgFreePath } from "@/lib/paths/org";
import { openProjectSwitcher } from "@/lib/projectSwitcher";

interface Command {
  id: string;
  title: string;
  description: string;
  icon: React.ReactNode;
  category: "navigation" | "settings" | "actions";
  action: () => void;
  keywords?: string[];
  /** False where running it would do nothing. Defaults to true. */
  available?: boolean;
}

interface CommandPaletteProps {
  isOpen: boolean;
  onClose: () => void;
  /** Whether the workspace is the page behind the palette. */
  inWorkspace: boolean;
  /**
   * Commands a host lists but cannot run, and why (the public demo: Settings
   * and Usage & billing, Forge/Demo/DemoCommandPalette.tsx). Each stays where
   * it is, grayed out with the reason; the highlight and Enter skip it, and a
   * click does nothing. Omitted, every command runs.
   */
  disabledCommands?: { ids: readonly string[]; reason: string };
}

/** Element focused when the palette opened, if focus can go back to it. */
function restorableFocus(element: Element | null): HTMLElement | null {
  if (!(element instanceof HTMLElement) || element === document.body) return null;
  return element;
}

export function CommandPalette({ isOpen, onClose, inWorkspace, disabledCommands }: CommandPaletteProps) {
    const [query, setQuery] = useState("");
    const [highlightedIndex, setHighlightedIndex] = useState(0);

    const inputRef = useRef<HTMLInputElement>(null);
    const modalContentRef = useRef<HTMLDivElement>(null);
    // Read during the opening render, before the search box takes focus.
    const [returnFocus] = useState(() => restorableFocus(document.activeElement));

    const currentProject = useProjectStore((state) => state.currentProject);
    const pathname = useRouterState({ select: (s) => s.location.pathname });
    const navigate = useNavigate();
    const host = useShortcutHost();
    const tourNav = useTourNavigation();
    
    // Focus the search box when opened.
    useEffect(() => {
      if (isOpen) {
        setQuery("");
        setHighlightedIndex(0);
        setTimeout(() => inputRef.current?.focus(), 50);
      }
    }, [isOpen]);

    const close = useCallback(() => {
      onClose();
      setQuery("");
    }, [onClose]);

    // Hand focus back to where it was when the palette goes away — however it
    // was closed, including the workspace's Escape, which closes it from
    // outside. In the workspace, the composer when it was nowhere in
    // particular. A command that took focus itself keeps it.
    const inWorkspaceRef = useRef(inWorkspace);
    inWorkspaceRef.current = inWorkspace;
    useEffect(() => () => {
      const active = document.activeElement;
      if (active && active !== document.body) return;
      if (returnFocus?.isConnected) returnFocus.focus();
      else if (inWorkspaceRef.current) focusChatInput();
    }, [returnFocus]);

    // Run a command: close first, so a command that moves focus (open the
    // terminal) keeps it.
    const runCommand = useCallback((command: Command) => {
      close();
      command.action();
    }, [close]);

    const goTo = (section: SettingsSection) => () =>
      navigate({ to: settingsPath(section) });
    const here = orgFreePath(pathname);
    const isAt = (path: string) => here === path || here.startsWith(`${path}/`);

    /** Open a workspace viewer for the current project, going there first if needed. */
    const openViewer = (open: (projectId: string) => void) => () =>
      host?.runInWorkspace(() => {
        const projectId = useProjectStore.getState().currentProject?.id;
        if (projectId) open(projectId);
      });

    // Define all commands
    const commands: Command[] = [
      // Navigation
      {
        id: "switch-project",
        title: "Switch project…",
        description: "Find a project or app by name, repo or app",
        icon: <ArrowLeftRight className="w-4 h-4" />,
        category: "navigation",
        keywords: ["project", "switch", "app", "repo", "open", "go"],
        // runCommand closes the palette first; the selector takes its place.
        action: openProjectSwitcher,
      },
      {
        id: "projects",
        title: "Projects",
        description: inWorkspace ? "Open projects panel" : "Open the projects panel in the workspace",
        icon: <FolderOpen className="w-4 h-4" />,
        category: "navigation",
        keywords: ["project", "folder", "open"],
        available: Boolean(currentProject),
        action: openViewer((id) => useViewerStore.getState().openProjectsViewer(id)),
      },
      {
        id: "worktrees",
        title: "Workspaces",
        description: inWorkspace ? "Open workspaces panel" : "Open the workspaces panel in the workspace",
        icon: <GitBranch className="w-4 h-4" />,
        category: "navigation",
        keywords: ["worktree", "branch", "workspace"],
        available: Boolean(currentProject),
        action: openViewer((id) => useViewerStore.getState().openWorktreesViewer(id)),
      },
      {
        id: "workflows",
        title: "Workflow Builder",
        description: "Open workflow builder",
        icon: <WorkflowsIcon className="w-4 h-4" />,
        category: "navigation",
        keywords: ["workflow", "automation", "flow"],
        available: here !== "/workflows" && !isAt("/workflows/library"),
        action: () => navigate({ to: workflowsPath() }),
      },
      {
        id: "automations",
        title: "Automations",
        description: "Workflows that run by themselves, in every project",
        icon: <CalendarClock className="w-4 h-4" />,
        category: "navigation",
        keywords: ["schedule", "trigger", "cron", "automation"],
        available: true,
        action: () => navigate({ href: onWorkflowsHref() }),
      },
      {
        id: "inbox",
        title: navigation.inbox.label,
        description: "Approvals, questions and automation problems waiting on you",
        icon: <Inbox className="w-4 h-4" />,
        category: "navigation",
        keywords: ["approval", "question", "waiting", "needs you", "notifications"],
        available: !isAt(navigation.inbox.path),
        action: () => navigate({ to: inboxPath() }),
      },
      {
        id: "phone",
        title: "Phone",
        description: "Call Reliant, and your phone chats",
        icon: <Phone className="w-4 h-4" />,
        category: "navigation",
        keywords: ["call", "voice", "talk"],
        available: !isAt("/phone"),
        action: () => navigate({ to: phonePath() }),
      },
      {
        id: "runs",
        title: navigation.runs.label,
        description: "Every run, including automation and agent runs",
        icon: <Activity className="w-4 h-4" />,
        category: "navigation",
        keywords: ["run", "history", "execution", "agent", "started"],
        available: !isAt(navigation.runs.path),
        action: () => navigate({ to: runsPath() }),
      },
      {
        id: "sandboxes",
        title: "Agent sandboxes",
        description: "Where your agents run: cloud sandboxes and computers you connect",
        icon: <Server className="w-4 h-4" />,
        category: "navigation",
        keywords: ["sandbox", "machine", "machines", "daemon", "computer", "compute"],
        available: !isAt(sandboxesPath()),
        action: () => navigate({ to: sandboxesPath() }),
      },
      {
        id: "usage-billing",
        title: "Usage & billing",
        description: "Your organization's usage and spend, per project, plan, credits and invoices",
        icon: <CreditCard className="w-4 h-4" />,
        category: "navigation",
        keywords: ["usage", "billing", "spend", "cost", "invoice", "credits", "plan"],
        available: !isAt("/usage"),
        action: () => navigate({ to: usageBillingPath() }),
      },
      // Settings sections
      {
        id: "settings",
        title: navigation.settings.label,
        description: "Open settings",
        icon: <Settings className="w-4 h-4" />,
        category: "settings",
        keywords: ["preferences", "config", "configuration"],
        available: !isAt(navigation.settings.path),
        action: () => navigate({ to: settingsPath() }),
      },
      {
        id: "shortcuts",
        title: "Keyboard Shortcuts",
        description: "View and customize shortcuts",
        icon: <Keyboard className="w-4 h-4" />,
        category: "settings",
        keywords: ["keys", "hotkeys", "bindings"],
        available: pathname !== "/settings/shortcuts",
        action: goTo('shortcuts'),
      },
      {
        id: "appearance",
        title: "Appearance",
        description: "Theme and display settings",
        icon: <Palette className="w-4 h-4" />,
        category: "settings",
        keywords: ["theme", "color", "dark", "light"],
        available: pathname !== "/settings/appearance",
        action: goTo('appearance'),
      },
      {
        id: "providers",
        title: "AI Providers",
        description: "Configure AI model providers",
        icon: <Bot className="w-4 h-4" />,
        category: "settings",
        keywords: ["api", "key", "openai", "anthropic", "claude"],
        available: pathname !== "/settings/ai",
        action: goTo('ai'),
      },
      {
        id: "privacy",
        title: "Privacy Settings",
        description: "Privacy and data settings",
        icon: <Shield className="w-4 h-4" />,
        category: "settings",
        keywords: ["data", "telemetry", "tracking"],
        available: pathname !== "/settings/privacy",
        action: goTo('privacy'),
      },
      {
        id: "developer",
        title: "Developer Settings",
        description: "Developer and debug options",
        icon: <Code className="w-4 h-4" />,
        category: "settings",
        keywords: ["debug", "dev", "advanced"],
        // Same rule as the settings nav: dev builds only.
        available: pathname !== "/settings/developer" && showDeveloperSettings(),
        action: goTo('developer'),
      },
      {
        id: "about",
        title: "About",
        description: "About Reliant",
        icon: <Info className="w-4 h-4" />,
        category: "settings",
        keywords: ["version", "info"],
        available: pathname !== "/settings/about",
        action: goTo('about'),
      },
      // Tours — restart either onboarding journey, or choose between them.
      {
        id: "tours",
        title: "Tours",
        description: "Choose a guided tour",
        icon: <Compass className="w-4 h-4" />,
        category: "actions",
        keywords: ["tour", "onboarding", "guide", "help", "walkthrough", "journey"],
        available: !tourNav.isPickerOpen,
        action: () => tourNav.openPicker("menu"),
      },
      ...availableJourneys().map((journey): Command => ({
        id: `tour-${journey.id}`,
        title: `Tour: ${journey.title}`,
        description: journey.description,
        icon: <Compass className="w-4 h-4" />,
        category: "actions",
        keywords: ["tour", "onboarding", "guide", "help", "walkthrough", journey.id],
        available: tourNav.currentJourney !== journey.id,
        action: () => tourNav.startJourney(journey.id, "menu"),
      })),
      // Actions — the same handlers as their keyboard shortcuts. Off the
      // workspace the toggle opens the terminal there rather than toggling a
      // panel nobody can see (lib/keyboard/scope).
      {
        id: "toggle-terminal",
        title: inWorkspace ? "Toggle Terminal" : "Open Terminal",
        description: inWorkspace ? "Show or hide terminal" : "Show the terminal in the workspace",
        icon: <Terminal className="w-4 h-4" />,
        category: "actions",
        keywords: ["console", "shell", "bash"],
        available: Boolean(currentProject),
        action: () => host?.run("onToggleTerminal"),
      },
      {
        id: "new-terminal",
        title: "New Terminal",
        description: inWorkspace ? "Create a new terminal tab" : "Open a new terminal in the workspace",
        icon: <Terminal className="w-4 h-4" />,
        category: "actions",
        keywords: ["console", "shell", "bash"],
        available: Boolean(currentProject),
        action: () => host?.run("onNewTerminal"),
      },
    ];
    const allCommands = commands.filter((command) => command.available !== false);

    // Filter commands based on query
    const filteredCommands = query.trim()
      ? allCommands.filter((cmd) => {
          const searchStr = `${cmd.title} ${cmd.description} ${cmd.keywords?.join(" ") || ""}`.toLowerCase();
          return searchStr.includes(query.toLowerCase());
        })
      : allCommands;

    // Group commands by category
    const groupedCommands = filteredCommands.reduce((acc, cmd) => {
      if (!acc[cmd.category]) acc[cmd.category] = [];
      acc[cmd.category].push(cmd);
      return acc;
    }, {} as Record<string, Command[]>);

    // Disabled commands (disabledCommands) are listed but never highlighted or run.
    const isDisabled = (command: Command | undefined) => !!command && !!disabledCommands?.ids.includes(command.id);
    /** The next runnable command's index from `from`, stepping `dir` and wrapping; -1 when none runs. */
    const step = (from: number, dir: 1 | -1) => {
      const count = filteredCommands.length;
      for (let k = 1; k <= count; k++) {
        const index = (((from + dir * k) % count) + count) % count;
        if (!isDisabled(filteredCommands[index])) return index;
      }
      return -1;
    };
    // The highlighted command: the one chosen, else the first runnable one from there.
    const highlight = filteredCommands[highlightedIndex] && !isDisabled(filteredCommands[highlightedIndex]) ? highlightedIndex : step(highlightedIndex - 1, 1);

    const categoryTitles: Record<string, string> = {
      navigation: "Navigation",
      settings: "Settings",
      actions: "Actions",
    };

    // Close on click outside - works when clicking anywhere outside the modal
    useEffect(() => {
      if (!isOpen) return;

      const handleClickOutside = (e: MouseEvent) => {
        const target = e.target as Node;
        // Close if click is outside the modal content (but allow clicking the backdrop)
        if (modalContentRef.current && !modalContentRef.current.contains(target)) {
          close();
        }
      };

      // Use a small delay to avoid closing immediately when opening
      const timeoutId = setTimeout(() => {
        document.addEventListener("mousedown", handleClickOutside);
      }, 100);

      return () => {
        clearTimeout(timeoutId);
        document.removeEventListener("mousedown", handleClickOutside);
      };
    }, [isOpen, close]);

    // Reset highlight when results change
    useEffect(() => {
      setHighlightedIndex(0);
    }, [query]);

    // Handle keyboard navigation
    const handleKeyDown = (e: React.KeyboardEvent) => {
      switch (e.key) {
        case "ArrowDown":
        case "ArrowUp": {
          e.preventDefault();
          const next = step(highlight, e.key === "ArrowDown" ? 1 : -1);
          if (next >= 0) setHighlightedIndex(next);
          break;
        }
        case "Enter":
          e.preventDefault();
          if (highlight >= 0 && filteredCommands[highlight]) {
            runCommand(filteredCommands[highlight]);
          }
          break;
        case "Escape":
          e.preventDefault();
          close();
          break;
      }
    };

    // Global Escape key handler - works even when modal loses focus
    useEffect(() => {
      if (!isOpen) return;

      const handleGlobalKeyDown = (e: KeyboardEvent) => {
        if (e.key === "Escape") {
          e.preventDefault();
          e.stopPropagation();
          close();
        }
      };

      // Use capture phase to catch Escape before other handlers
      document.addEventListener("keydown", handleGlobalKeyDown, true);
      return () => {
        document.removeEventListener("keydown", handleGlobalKeyDown, true);
      };
    }, [isOpen, close]);

    // Auto-scroll highlighted item into view
    useEffect(() => {
      if (highlight >= 0 && modalContentRef.current) {
        const element = modalContentRef.current.querySelector(`[data-index="${highlight}"]`);
        element?.scrollIntoView({ block: "nearest", behavior: "smooth" });
      }
    }, [highlight]);

    if (!isOpen) return null;

    return createPortal(
      <div 
        className="fixed inset-0 z-50 flex items-start justify-center pt-[10vh]"
        data-modal-open="true"
      >
        {/* Backdrop */}
        <div className="absolute inset-0 bg-black/50" />
        
        {/* Modal */}
        <div 
          ref={modalContentRef}
          className="relative w-full max-w-2xl bg-background border border-border rounded-lg shadow-2xl overflow-hidden"
        >
          {/* Search input */}
          <div className="flex items-center gap-2 px-4 py-3 border-b border-border">
            <Search className="w-4 h-4 text-muted-foreground flex-shrink-0" />
            <input
              ref={inputRef}
              type="text"
              value={query}
              onChange={(e) => setQuery(e.target.value)}
              onKeyDown={handleKeyDown}
              placeholder="Type a command..."
              className="flex-1 bg-transparent text-sm font-mono outline-none placeholder:text-muted-foreground"
              autoFocus
            />
          </div>

          {/* Results */}
          <div className="max-h-[60vh] overflow-y-auto">
            {filteredCommands.length === 0 ? (
              <div className="px-4 py-8 text-center">
                <p className="text-sm text-muted-foreground font-mono">No commands found</p>
              </div>
            ) : (
              <div className="py-1">
                {Object.entries(groupedCommands).map(([category, commands]) => (
                  <div key={category}>
                    <div className="px-4 py-2 text-xs font-medium text-muted-foreground border-b border-border/50 bg-muted/30">
                      {categoryTitles[category] || category}
                    </div>
                    {commands.map((cmd) => {
                      const globalIndex = filteredCommands.indexOf(cmd);
                      if (disabledCommands && isDisabled(cmd)) {
                        // Listed where it is, inert: not a button, out of the tab order, the reason in place of its description.
                        return (
                          <div
                            key={cmd.id}
                            data-index={globalIndex}
                            data-disabled=""
                            aria-disabled="true"
                            title={disabledCommands.reason}
                            className="w-full flex items-center gap-3 px-4 py-2 text-left border-2 border-transparent rounded-md cursor-not-allowed text-muted-foreground"
                          >
                            <div className="flex-shrink-0">{cmd.icon}</div>
                            <div className="flex-1 min-w-0">
                              <div className="text-sm font-medium truncate">{cmd.title}</div>
                              <div className="text-xs truncate">{disabledCommands.reason}</div>
                            </div>
                          </div>
                        );
                      }
                      return (
                        <button
                          key={cmd.id}
                          data-index={globalIndex}
                          onClick={() => runCommand(cmd)}
                          onMouseEnter={() => setHighlightedIndex(globalIndex)}
                          className={cn(
                            "w-full flex items-center gap-3 px-4 py-2 text-left transition-colors",
                            highlight === globalIndex 
                              ? "bg-accent border-2 border-primary rounded-md text-foreground" 
                              : "hover:bg-muted/50 border-2 border-transparent rounded-md"
                          )}
                        >
                          <div className={cn(
                            "flex-shrink-0",
                            highlight === globalIndex ? "text-primary-ink" : "text-muted-foreground"
                          )}>
                            {cmd.icon}
                          </div>
                          <div className="flex-1 min-w-0">
                            <div className={cn(
                              "text-sm font-medium truncate",
                              highlight === globalIndex ? "text-foreground font-semibold" : ""
                            )}>{cmd.title}</div>
                            <div className={cn(
                              "text-xs truncate",
                              highlight === globalIndex ? "text-foreground/70" : "text-muted-foreground"
                            )}>{cmd.description}</div>
                          </div>
                        </button>
                      );
                    })}
                  </div>
                ))}
              </div>
            )}
          </div>

          {/* Footer */}
          <div className="px-4 py-2 border-t border-border bg-muted/30 flex items-center gap-3 text-xs text-muted-foreground">
            <span><kbd className="px-1 py-0.5 bg-muted rounded border border-border/50">↑↓</kbd> Navigate</span>
            <span><kbd className="px-1 py-0.5 bg-muted rounded border border-border/50">Enter</kbd> Run</span>
            <span><kbd className="px-1 py-0.5 bg-muted rounded border border-border/50">Esc</kbd> Close</span>
          </div>
        </div>
      </div>,
      document.body
    );
}