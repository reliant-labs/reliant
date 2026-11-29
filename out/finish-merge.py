from pathlib import Path
import subprocess
root = Path(__file__).resolve().parent.parent
# Retain main's mapping assertions alongside the new generated-message client.
f = 'frontends/web/src/services/controlPlane/ml/__tests__/mlWire.test.ts'
p = root / f
p.write_text(subprocess.check_output(['git', 'show', ':3:' + f], cwd=root, text=True))
# Keep imports at the top after combining the two implementations.
import re
for f in ['frontends/web/src/services/controlPlane/ml/mlApi.ts', 'frontends/web/src/components/Forge/Ml/MlParts.tsx', 'frontends/web/src/fixtures/shop/handlers/ml.ts']:
    p = root / f
    s = p.read_text()
    imports = re.findall(r'^import[\s\S]*?;\n', s, re.M)
    s = re.sub(r'^import[\s\S]*?;\n', '', s, flags=re.M)
    pos = s.index('\n\n', s.index('*/')) + 2
    s = s[:pos] + '\n'.join(imports) + '\n' + s[pos:]
    p.write_text(s)
