// Copyright (c) 2025 Reliant Labs

/**
 * What a project is, and the two ways to add one — the one wording used by
 * every surface that talks about projects (the Add project dialog, the
 * first-run state, Settings → Projects, the sidebar's project menu, mobile).
 *
 * The model it describes (internal/db/core/project_worktree.go): a project is
 * a code repository (a git remote or a local path), may hold several nested
 * repositories, owns its chats and workspaces (git worktrees), and can be
 * checked out on several machines. "Workspace" means a worktree here and
 * nowhere else; the computer a project runs on is a "machine".
 */

/** The definition, shown under every "Projects" heading. */
export const PROJECT_DEFINITION =
  "A project is a codebase Reliant works in: one Git repository, or a folder that holds several. " +
  "Its chats and workspaces live inside it, and it can be checked out on any of your machines.";

/** The definition's first sentence, for tight spots (a menu footer). */
export const PROJECT_DEFINITION_SHORT =
  "A project is a codebase Reliant works in: one Git repository, or a folder that holds several.";

/** The empty state, wherever there are no projects yet. */
export const NO_PROJECTS_COPY =
  "Add a codebase — clone a repository or open a folder — and Reliant will start working in it.";

/** The umbrella action, and its two methods. "New project" is reserved for creating an empty one. */
export const ADD_PROJECT_LABEL = "Add project";
export const CLONE_REPOSITORY_LABEL = "Clone a repository";
export const OPEN_FOLDER_LABEL = "Open a folder";

/**
 * With no machine connected, adding a project cannot work: a project's code
 * lives on a machine. These lead the Projects page, its empty state and the
 * Add project dialog to the step that fixes it (chatSetupPath).
 */
export const CONNECT_MACHINE_LABEL = "Connect a machine";
export const PROJECT_NEEDS_MACHINE_COPY =
  "A project's code lives on a machine: a cloud machine Reliant runs for you, or your own computer. Connect one to clone a repository or open a folder.";
/** The same step for a person who has a machine that cannot run chats (failed, or never connected): never "Connect a machine". */
export const CHECK_MACHINE_LABEL = "Check your machine";
export const PROJECT_MACHINE_NOT_READY_COPY =
  "A project's code lives on a machine, and yours can't take one right now. Check it in Machines to clone a repository or open a folder.";

/**
 * The third method: a project with no checkout (Project.no_checkout). It
 * needs no machine, so it is offered always, beside Connect a machine.
 */
export const NO_CHECKOUT_PROJECT_LABEL = "Start without a repo";
export const NO_CHECKOUT_PROJECT_COPY =
  "A project that lives in Reliant only: chats and automations run with no machine (web, GTM and workflow tools). No repository or folder.";
/** Where a checkout-only surface would be, for a project with no checkout. */
export const NO_CHECKOUT_EMPTY_COPY = "This project has no checkout: it lives in Reliant only.";

/** Removing a project forgets the record only. */
export const REMOVE_PROJECT_HINT = "Remove from Reliant (files stay on disk)";
