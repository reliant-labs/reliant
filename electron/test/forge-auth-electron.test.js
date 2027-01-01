// Whose API calls the app's proxy serves, in a real Electron: which headers
// and which frame it reports decide it, and no fake can vouch for those.
// On Linux it runs under xvfb; without a display or the binary it is skipped.

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const { spawnSync } = require('node:child_process');

const MAIN = path.join(__dirname, 'forge-auth-electron-main.js');

/** The command that runs Electron here, or why there is none. */
function electronCommand() {
  let binary;
  try {
    binary = require('electron');
  } catch (err) {
    return { skip: `no Electron binary: ${err.message}` };
  }
  if (typeof binary !== 'string' || !fs.existsSync(binary)) return { skip: 'no Electron binary' };
  if (process.platform !== 'linux') return { command: [binary] };
  const missing = spawnSync('ldd', [binary], { encoding: 'utf8' }).stdout?.match(/\S+(?= => not found)/g);
  if (missing) return { skip: `Electron misses ${missing.join(', ')}` };
  const flags = ['--no-sandbox', '--disable-gpu'];
  if (process.env.DISPLAY) return { command: [binary, ...flags] };
  if (spawnSync('which', ['xvfb-run']).status !== 0) return { skip: 'no display and no xvfb-run' };
  return { command: ['xvfb-run', '-a', binary, ...flags] };
}

const { command, skip } = electronCommand();

test("the proxy serves the app's own window and no other page", { skip }, () => {
  const env = { ...process.env };
  delete env.ELECTRON_RUN_AS_NODE;
  const run = spawnSync(command[0], [...command.slice(1), MAIN], { encoding: 'utf8', timeout: 60_000, env });
  const line = (run.stdout || '').split('\n').find((l) => l.startsWith('{"got"'));
  assert.ok(line, `Electron gave no result (status ${run.status}, ${run.error}): ${run.stderr}`);
  const { got, arrived } = JSON.parse(line);
  assert.deepEqual(got, {
    app: [200, 200, 200, 200],
    site: [403, 403, 403, 403],
    framed: [403, 403, 403, 403],
    tab: [403, 403, 403, 403],
  });
  assert.deepEqual(arrived, [
    'GET /cp/app app://bundle session=s',
    'POST /cp/app app://bundle session=s',
    'GET /reliant/app - session=s',
    'POST /reliant/app - session=s',
  ]);
});
