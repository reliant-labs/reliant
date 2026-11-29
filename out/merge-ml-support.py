from pathlib import Path
import subprocess
root = Path(__file__).resolve().parent.parent
src = root / 'frontends/web/src'
def main(file):
    return subprocess.check_output(['git', 'show', ':3:frontends/web/src/' + file], cwd=root, text=True)
def append(file, text):
    p = src / file
    p.write_text(p.read_text() + '\n' + text)
# Keep main's legacy page support alongside the expanded generated-message API.
f = 'services/controlPlane/ml/types.ts'
append(f, main(f).split('// ── Machines')[1].join(['// ── Machines', '']) if False else main(f)[main(f).index('// ── Machines'):])
f = 'services/controlPlane/ml/wire.ts'
p = src / f
p.write_text(main(f))
f = 'services/controlPlane/ml/mlApi.ts'
p = src / f
s = p.read_text()
t = main(f)
imports = t[t.index('import type {\n'):t.index('/**\n * `transport`')]
# Duplicate entitlement imports are supplied by the expanded API already.
imports = imports.replace('  CallOptions,\n', '').replace('  EntitlementRequestResult,\n', '').replace('  MlOutcome,\n', '').replace('  OrgEntitlement,\n', '')
imports = imports.replace('entitlementsOf, ', '').replace('requestResultOf, ', '')
s += '\n' + imports + '\n' + t[t.index('async function outcome'):t.index('export async function getMyOrgEntitlements')] + t[t.index('export function getMachines'):]
p.write_text(s)
f = 'hooks/ml-queries.ts'
p = src / f
s = p.read_text()
t = main(f)
keys = t[t.index('  machines:'):t.index('const READ')].split('};')[0]
s = s.replace('  /** One rpc', keys + '  /** One rpc')
s += '\n' + t[t.index('export function useMlMachines'):]
p.write_text(s)
# Legacy hooks use the same transport without imposing extra methods on test doubles.
s = p.read_text().replace('import { useMlApi }', 'import { useMlApi, useLegacyMlApi }')
start = s.index('export function useMlMachines')
s = s[:start] + s[start:].replace('useMlApi()', 'useLegacyMlApi()')
p.write_text(s)
f = 'services/controlPlane/ml/MlApiContext.tsx'
append(f, '''/** Original six-page reads on the current scope's transport. */
export function useLegacyMlApi() {
  const transport = useTransport(appTransport);
  return {
    getMachines: (req: Parameters<typeof ml.getMachines>[0], opts?: CallOptions) => ml.getMachines(req, opts, transport),
    getStack: (req: Parameters<typeof ml.getStack>[0], opts?: CallOptions) => ml.getStack(req, opts, transport),
    listFindings: (req: Parameters<typeof ml.listFindings>[0], opts?: CallOptions) => ml.listFindings(req, opts, transport),
    listRuns: (req: Parameters<typeof ml.listRuns>[0], opts?: CallOptions) => ml.listRuns(req, opts, transport),
    listModels: (req: Parameters<typeof ml.listModels>[0], opts?: CallOptions) => ml.listModels(req, opts, transport),
    listInferenceServices: (req: Parameters<typeof ml.listInferenceServices>[0], opts?: CallOptions) => ml.listInferenceServices(req, opts, transport),
  };
}
''')
f = 'components/Forge/Ml/MlParts.tsx'
append(f, 'import type { MlPodStartBreakdown } from "@/services/controlPlane/ml/types";\nimport { seconds } from "./mlModel";\n' + main(f)[main(f).index('/**\n * Where a pod'):])
p = src / f
s = p.read_text().replace('  view: MlView;','  view: MlView | "machines" | "stack";')
s = s.replace('  const early = ML_EARLY_ACCESS_VIEWS.includes(view);', '  view = view === "machines" ? "fleet" : view === "stack" ? "setup" : view;\n  const early = ML_EARLY_ACCESS_VIEWS.includes(view);')
p.write_text(s)
# New ML fixture domains must not resolve to main's legacy model/ml.ts file.
for f in ['fixtures/shop/handlers/ml.ts', 'fixtures/shop/__tests__/mlWorld.test.ts']:
    p = src / f
    p.write_text(p.read_text().replace('"../model/ml"', '"../model/ml/index"'))
# Preserve the legacy page tests, mounting their original page components directly.
f = 'components/Forge/Ml/__tests__/MlPages.test.tsx'
p = src / f
s = p.read_text().replace('import { MlGatedView } from "../MlRoute";', '''import { MlMachinesPage } from "../MlMachinesPage";
import { MlStackPage } from "../MlStackPage";
import { MlRecommendationsPage } from "../MlRecommendationsPage";
import { MlRunsPage } from "../MlRunsPage";
import { MlModelsPage } from "../MlModelsPage";
import { MlInferencePage } from "../MlInferencePage";
import { MlGateContext } from "../mlGate";''')
s = s.replace('function renderView(view: MlView)', 'function renderView(view: MlView | "machines" | "stack")')
s = s.replace('      <MlGatedView view={view} app="" onApp={() => {}} />', '''      <MlGateContext.Provider value={{ orgId: DEMO_ORG, refuse: () => {} }}>
        {view === "machines" ? <MlMachinesPage /> : view === "stack" ? <MlStackPage /> : view === "recommendations" ? <MlRecommendationsPage /> : view === "runs" ? <MlRunsPage app="" onApp={() => {}} /> : view === "models" ? <MlModelsPage app="" onApp={() => {}} /> : <MlInferencePage app="" onApp={() => {}} />}
      </MlGateContext.Provider>''')
p.write_text(s)
