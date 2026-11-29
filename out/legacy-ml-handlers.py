from pathlib import Path
import subprocess
root = Path(__file__).resolve().parent.parent
f = 'frontends/web/src/fixtures/shop/handlers/ml.ts'
t = subprocess.check_output(['git', 'show', ':3:' + f], cwd=root, text=True)
imports = t[t.index('import {\n'):t.index('import { demoNow')]
imports = imports.replace('  MlEarlyAccessService,\n', '').replace('import type { MockHandlers } from "@reliantlabs/forge-web-runtime/mock-transport";\n', '')
body = t[t.index('const rpc ='):].replace('export const ML_RPCS', 'const LEGACY_ML_RPCS').replace('ML_RPCS.', 'LEGACY_ML_RPCS.').replace('export function mlHandlers', 'export function legacyMlHandlers')
p = root / f
p.write_text(p.read_text() + '\n' + imports + '\n' + body)
