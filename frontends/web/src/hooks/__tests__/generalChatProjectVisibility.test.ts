import { create } from "@bufbuild/protobuf";
import { describe, expect, it } from "vitest";

import { HostedAppsState, ListProjectsResponseSchema, ListProjectsWithAppsResponseSchema } from "@/gen/reliant/v1/project_pb";
import { projectsOf } from "@/hooks/project-queries";
import { catalogFromResponse } from "@/services/projects/catalog";

const regular = { id: "regular", name: "General", noCheckout: true };
const backing = { id: "backing", name: "General", noCheckout: true, systemGeneralChat: true };

describe("General chat project visibility", () => {
  it("excludes the system project from the ordinary list without mutating the wire response", () => {
    const response = create(ListProjectsResponseSchema, { projects: [backing, regular] });
    expect(projectsOf(response).map(({ id }) => id)).toEqual([regular.id]);
    expect(response.projects.map(({ id }) => id)).toEqual([backing.id, regular.id]);
  });

  it("excludes only the marked project from the project catalog", () => {
    const response = create(ListProjectsWithAppsResponseSchema, {
      projects: [{ project: backing }, { project: regular }],
      hostedAppsState: HostedAppsState.UNAVAILABLE,
    });
    expect(catalogFromResponse(response).rows.map(({ key }) => key)).toEqual([regular.id]);
  });
});
