from pathlib import Path
import re

root = Path(__file__).resolve().parent.parent
pattern = re.compile(r'<<<<<<< HEAD\n(.*?)=======\n(.*?)>>>>>>> refs/remotes/origin/main\n', re.S)
files = [
'components/Forge/Console/__tests__/paths.test.ts', 'components/Forge/Console/paths.ts',
'components/Forge/Demo/__tests__/DemoWelcome.test.tsx', 'components/Forge/Ml/MlParts.tsx',
'components/Forge/Ml/MlRoute.tsx', 'components/Forge/Ml/__preview__/MlPreview.tsx',
'components/Forge/Ml/__tests__/MlGate.test.tsx', 'components/Layout/sidebar/__tests__/mlNav.test.ts',
'components/Layout/sidebar/navConfig/items.tsx', 'fixtures/shop/__tests__/mlOverlays.test.tsx',
'fixtures/shop/handlers/ml.ts', 'fixtures/shop/index.ts', 'forgeConsoleRoutes.tsx',
'hooks/ml-queries.ts', 'routeSchemas.ts', 'services/controlPlane/ml/MlApiContext.tsx',
'services/controlPlane/ml/__tests__/mlWire.test.ts', 'services/controlPlane/ml/mlApi.ts',
'services/controlPlane/ml/types.ts', 'services/controlPlane/ml/wire.ts',
]
for file in files:
    path = root / 'frontends/web/src' / file
    index = 0
    def resolve(match):
        global index
        i = index
        index += 1
        ours, theirs = match.groups()
        # The expanded ML implementation supersedes the original six-page implementation.
        # Preserve main's independent gate fixes and non-ML additions.
        if file == 'fixtures/shop/index.ts':
            return theirs
        if file == 'components/Forge/Demo/__tests__/DemoWelcome.test.tsx':
            return ours.replace('"speed-insights"', '"site-insights", "site-insights/seo", "site-insights/accessibility"')
        if file == 'forgeConsoleRoutes.tsx' and i == 0:
            return theirs.replace('ML_VIEWS,', 'ML_VIEWS, mlViewOf,')
        if file == 'components/Forge/Ml/MlRoute.tsx':
            if i in (3, 4):
                return theirs
            if i == 5:
                return theirs.replace('<MlPage view={view} app={app} onApp={onApp} />', '<MlPage view={view} sub={sub} />')
        if file == 'components/Forge/Ml/__tests__/MlGate.test.tsx':
            if i == 0:
                return ours + 'import { Code, ConnectError } from "@connectrpc/connect";\n'
            if i in (1, 6, 10):
                return theirs.replace('"machines"', '"fleet"').replace('"stack"', '"setup"').replace('getStack: vi.fn(async () =>', 'read: vi.fn(async () =>').replace('mlKeys.stack("org-1")', '[...mlKeys.all("org-1"), "read"]').replace('getMachines: vi.fn(),\n      getStack: vi.fn(),\n      listFindings: vi.fn(),\n      listRuns: vi.fn(),\n      listModels: vi.fn(),\n      listInferenceServices: vi.fn(),', 'read: vi.fn() as MlApi["read"],').replace('[mlApi.getMachines, mlApi.getStack, mlApi.listFindings, mlApi.listRuns, mlApi.listModels, mlApi.listInferenceServices]', '[mlApi.read]')
            if i == 13:
                # Keep the new pending-request isolation proof as well as the expanded page assertions.
                return theirs[:theirs.index('  it("shows the empty state')].replace('"stack"', '"setup"') + ours
        return ours
    path.write_text(pattern.sub(resolve, path.read_text()))

# SOURCE and the token proto reflect main's newer vendored control-plane revision.
for file in ['proto-vendor/controlplane/SOURCE', 'proto-vendor/controlplane/services/access_token/v1/access_token.proto']:
    path = root / file
    path.write_text(pattern.sub(lambda m: m.group(2), path.read_text()))
