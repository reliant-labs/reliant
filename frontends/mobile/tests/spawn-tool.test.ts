import { expect, it } from "@jest/globals";
import { isSpawnTool } from "@reliantlabs/app-core/spawn-tool";
import { spawnToolFixture } from "@reliantlabs/app-core/spawn-tool-fixture";

it.each(spawnToolFixture)("classifies %s consistently with web", (name, surfaced) => {
  expect(isSpawnTool(name)).toBe(surfaced);
});
