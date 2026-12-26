// Copyright (c) 2025 Reliant Labs

/**
 * What a project is, and the ways to add one — the one wording used by every
 * surface that talks about projects (the Add project dialog, the first-run
 * state, Settings → Projects, the sidebar's project menu, mobile).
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
  "Start something new, or bring code you already have: clone a repository or open a folder.";

/** The umbrella action, and its methods. "New project" makes a new folder. */
export const ADD_PROJECT_LABEL = "Add project";
export const NEW_PROJECT_LABEL = "New project";
export const CLONE_REPOSITORY_LABEL = "Clone a repository";
export const OPEN_FOLDER_LABEL = "Open a folder";

export const NEW_PROJECT_COPY = "Start something from scratch. Reliant makes the folder for you.";
export const NEW_PROJECT_NO_MACHINE_COPY = "Start something from scratch, once a machine is connected.";

/**
 * With no machine connected, a project has nowhere to keep files. These lead
 * the Projects page, its empty state and the Add project dialog to the step
 * that fixes it (chatSetupPath).
 */
export const CONNECT_MACHINE_LABEL = "Connect a machine";
export const PROJECT_NEEDS_MACHINE_COPY =
  "Connect your own computer, which is free, or use a cloud machine Reliant runs for you.";
/** The same step for a person who has a machine that cannot run chats (failed, or never connected): never "Connect a machine". */
export const CHECK_MACHINE_LABEL = "Check your machine";
export const PROJECT_MACHINE_NOT_READY_COPY =
  "A project's files live on a machine, and yours can't take one right now. Check it in Machines to start a project, clone a repository or open a folder.";

/** What works with no machine at all; the chat can be carried into a project later (ContinueChatInProject). */
export const CHAT_WITHOUT_PROJECT_LABEL = "Chat without a project";
export const CHAT_WITHOUT_PROJECT_COPY = "Start talking now. You can continue the chat in a project later.";

/**
 * A project with no checkout (Project.no_checkout). It needs no machine, and it
 * can never be given one: the server fixes this when the project is created.
 */
export const NO_CHECKOUT_PROJECT_LABEL = "Start without a repo";
export const NO_CHECKOUT_PROJECT_COPY =
  "A chat-only project: chats and automations use the web and your integrations, with no machine. " +
  "It stays chat-only; to build with files, connect a machine and create a new project.";
/** Where a checkout-only surface would be, for a project with no checkout. */
export const NO_CHECKOUT_EMPTY_COPY = "This project has no checkout: it lives in Reliant only.";

/** Removing a project forgets the record only. */
export const REMOVE_PROJECT_HINT = "Remove from Reliant (files stay on disk)";
