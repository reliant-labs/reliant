// Copyright (c) 2026 Reliant Labs

/**
 * Deleting a project deletes the hosted apps its own repository holds (owner,
 * 2026-12-10): the remove dialog names them before the person confirms, and
 * names the ones kept because another project holds them. A nested
 * repository's app, and a forge.yaml the org never deployed, are not listed.
 */

import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";

import { ProjectAppDeletionStatus } from "@/gen/reliant/v1/project_pb";
import { keptAppsNotice } from "@/hooks/project-queries";
import type { AppChipModel, ProjectCatalog, ProjectCatalogRow } from "@/services/projects/catalog";
import type { Project } from "@/store/projectStore";

const state = vi.hoisted(() => ({ catalog: undefined as ProjectCatalog | undefined }));
vi.mock("@/hooks/project-catalog-queries", () => ({
  useProjectCatalog: () => ({ catalog: state.catalog, isLoading: false, error: null, refetch: () => {} }),
}));

// An org admin's dialog; a member's is RemoveProjectModal.kept.test.tsx.
vi.mock("@/components/Forge/orgAuthority", () => ({ useOrgAuthority: () => "admin" }));
vi.mock("@/hooks/chat-queries", () => ({
  useChatList: () => ({ data: [] }),
  useArchivedChats: () => ({ data: [], hasNextPage: false }),
}));
vi.mock("@/hooks/trigger-queries", () => ({ useTriggers: () => ({ data: [] }) }));

const { RemoveProjectModal, appsThatGo } = await import("../RemoveProjectModal");

const chip = (name: string, repoId: string, hosted = true): AppChipModel => ({
  name,
  link: "name",
  state: hosted ? "live" : "not_deployed",
  repoId,
  subpath: "",
  isStaticSite: false,
  environments: hosted ? ["prod"] : [],
  ...(hosted ? { hosted: { name, createdAt: "", environments: ["prod"], hasStaticSite: false, sources: [], warning: "" } } : {}),
});

const project = (id: string, apps: AppChipModel[], repos = [{ id: `root-${id}`, name: id, relativePath: "", remote: "" }]): ProjectCatalogRow => ({
  kind: "project",
  key: id,
  name: id,
  activityAt: 0,
  project: { id, name: id, path: `/src/${id}`, is_git_repo: true, last_active: "", created_at: "", updated_at: "", is_forge: true } as unknown as Project,
  shared: false,
  repos,
  apps,
  checkouts: [],
  hasCheckout: true,
});

const doomed = project(
  "doomed",
  [chip("doomed-site", "root-doomed"), chip("shared-api", "root-doomed"), chip("draft", "root-doomed", false), chip("nested-app", "nested-doomed")],
  [
    { id: "root-doomed", name: "doomed", relativePath: "", remote: "" },
    { id: "nested-doomed", name: "nested", relativePath: "nested", remote: "" },
  ],
);
const other = project("other", [chip("shared-api", "root-other")]);

afterEach(() => {
  cleanup();
  state.catalog = undefined;
});

describe("the remove dialog's apps", () => {
  it("lists the project's own hosted apps that go, and the ones another project keeps", () => {
    state.catalog = { orgId: "o", hostedAppsState: "ok", rows: [doomed, other] };
    expect(appsThatGo(state.catalog, "doomed")).toEqual({ going: ["doomed-site"], kept: ["shared-api"] });

    render(<RemoveProjectModal isOpen onClose={() => {}} onConfirm={() => {}} project={doomed.project} />);
    expect(screen.getAllByTestId("remove-project-app").map((el) => el.textContent)).toEqual(["doomed-site"]);
    expect(screen.getByTestId("remove-project-apps").textContent).toContain("If it has sign-in, its users' accounts go with it.");
    expect(screen.getByTestId("remove-project-apps-kept").textContent).toContain("shared-api");
    expect(screen.getByTestId("remove-project-confirm").textContent).toBe("Remove project and apps");
  });

  it("says nothing about apps for a project with none", () => {
    state.catalog = { orgId: "o", hostedAppsState: "ok", rows: [other, project("plain", [])] };
    render(<RemoveProjectModal isOpen onClose={() => {}} onConfirm={() => {}} project={project("plain", []).project} />);
    expect(screen.queryByTestId("remove-project-apps")).toBeNull();
    expect(screen.getByTestId("remove-project-confirm").textContent).toBe("Remove project");
  });
});

describe("the remove dialog's consequences", () => {
  it.each([
    ["with apps", doomed],
    ["without apps", project("plain", [])],
  ])("names the chats, the memory and the 7 days, for a project %s", (_, row) => {
    state.catalog = { orgId: "o", hostedAppsState: "ok", rows: [row, other] };
    render(<RemoveProjectModal isOpen onClose={() => {}} onConfirm={() => {}} project={row.project} />);
    const words = screen.getByRole("dialog").textContent?.replace(/\s+/g, " ");
    expect(words).toContain(
      "Reliant removes this project with its chats, automations, settings and what it remembers about the project. You can restore it for 7 days from Recently deleted on the Projects page; after that they are deleted for good.",
    );
    expect(words).toContain("Nothing on disk is deleted");
    // The folder is refused until the purge or a restore, so no promise to add it back.
    expect(words).not.toContain("at any time");
  });
});

describe("keptAppsNotice", () => {
  it("is silent when every app went, and names each one kept and why", () => {
    expect(keptAppsNotice([{ app: "a", status: ProjectAppDeletionStatus.SCHEDULED, message: "" }])).toBeNull();
    expect(
      keptAppsNotice([
        { app: "a", status: ProjectAppDeletionStatus.SCHEDULED, message: "" },
        { app: "b", status: ProjectAppDeletionStatus.NEEDS_ADMIN, message: "" },
        { app: "c", status: ProjectAppDeletionStatus.PENDING, message: "" },
      ]),
    ).toBe("b was kept: deleting an app needs an org owner or admin. c will be deleted once the control plane answers.");
  });
});
