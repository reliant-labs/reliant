// Copyright (c) 2026 Reliant Labs

import { cleanup, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it } from "vitest";

import { markHues, ProjectMarkScope } from "../../Layout/ProjectMark";
import { AppTag } from "./blend/AppTag";
import { ProjectFilter } from "./severalProjects";

afterEach(cleanup);

it("keeps duplicate-name filter marks matched to their keyed app tags", () => {
  const apps = [
    { key: "proj-shop-a", name: "Shop", app: "shop-a" },
    { key: "proj-shop-b", name: "Shop", app: "shop-b" },
  ];
  render(
    <ProjectMarkScope projects={apps}>
      <ProjectFilter apps={apps} only={undefined} onChange={() => {}} />
      {apps.map((app) => <AppTag key={app.key} app={app} />)}
    </ProjectMarkScope>,
  );

  const hues = markHues(apps.map((app) => app.key));
  expect(new Set(hues.values()).size).toBe(2);
  for (const app of apps) {
    const filterMark = within(screen.getByTestId(`project-filter-${app.app}`)).getByTestId("project-mark");
    const tagMark = within(screen.getByTestId(`app-tag-${app.app}`)).getByTestId("project-mark");
    expect(filterMark).toHaveAttribute("data-hue", hues.get(app.key));
    expect(filterMark.getAttribute("data-hue")).toBe(tagMark.getAttribute("data-hue"));
  }
});
