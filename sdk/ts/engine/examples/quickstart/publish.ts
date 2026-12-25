import { readFile } from "node:fs/promises";
import { Engine } from "@reliantlabs/engine";

const engine = new Engine({ apiKey: process.env.RELIANT_ENGINE_KEY });

// Publishing the same file again changes nothing; a changed file becomes v2.
const { version } = await engine.workflows.publish({
  workflow: await readFile(new URL("./triage.yaml", import.meta.url), "utf8"),
});
console.log(`published ${version.name}@v${version.version}`);
