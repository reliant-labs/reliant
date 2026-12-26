// Each installer must carry exactly the backend its app runs. Up to v1.90.0
// every one carried both architectures': a third of the download was dead
// weight, and the .deb and NSIS hooks put the arm64 binary on $PATH as
// `reliant` on x64 machines.

const test = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { spawnSync } = require('node:child_process');

const ELECTRON_DIR = path.join(__dirname, '..');
const hook = require('../build/one-backend.js');
const { BACKEND_DIRS, backendDirFor, keepOneBackend } = hook;
const { PLATFORMS } = require('../scripts/pack-desktop.js');

const X64 = 1;
const ARM64 = 3;
const silent = { log() {} };

function tempDir(t) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'one-backend-'));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  return dir;
}

// The smallest file whose header names the platform and architecture.
function executable(dir) {
  const b = Buffer.alloc(256);
  const arm = dir.endsWith('arm64');
  if (dir.startsWith('linux')) {
    b.writeUInt32BE(0x7f454c46, 0);
    b.writeUInt16LE(arm ? 0xb7 : 0x3e, 18);
  } else if (dir.startsWith('mac')) {
    b.writeUInt32LE(0xfeedfacf, 0);
    b.writeUInt32LE(arm ? 0x0100000c : 0x01000007, 4);
  } else {
    b.write('MZ', 0, 'latin1');
    b.writeUInt32LE(0x80, 0x3c);
    b.write('PE\0\0', 0x80, 'latin1');
    b.writeUInt16LE(arm ? 0xaa64 : 0x8664, 0x84);
  }
  return b;
}

// An unpacked app as electron-builder hands it to afterPack.
function packedApp(t, electronPlatformName, arch, backends) {
  const appOutDir = tempDir(t);
  const resources =
    electronPlatformName === 'darwin'
      ? path.join(appOutDir, 'Reliant.app', 'Contents', 'Resources')
      : path.join(appOutDir, 'resources');
  const server = path.join(resources, 'server');
  fs.mkdirSync(resources, { recursive: true });
  const exe = electronPlatformName === 'win32' ? 'reliant-backend.exe' : 'reliant-backend';
  for (const [dir, contents] of Object.entries(backends)) {
    fs.mkdirSync(path.join(server, dir), { recursive: true });
    if (contents) fs.writeFileSync(path.join(server, dir, exe), contents);
  }
  return {
    server,
    context: { appOutDir, electronPlatformName, arch, packager: { appInfo: { productFilename: 'Reliant' } } },
  };
}

test('each platform and architecture keeps its own backend and nothing else', (t) => {
  for (const [platform, dirs] of Object.entries(BACKEND_DIRS)) {
    for (const [arch, keep] of [[X64, dirs.x64], [ARM64, dirs.arm64]]) {
      const both = Object.fromEntries(Object.values(dirs).map((d) => [d, executable(d)]));
      const { server, context } = packedApp(t, platform, arch, both);
      keepOneBackend(context, { log: silent });
      assert.deepEqual(fs.readdirSync(server), [keep], `${platform} ${arch}`);
    }
  }
});

test('the directories are the ones the release packages and the app resolves', () => {
  assert.deepEqual(Object.values(BACKEND_DIRS.darwin).sort(), [...PLATFORMS.mac.backends].sort());
  assert.deepEqual(Object.values(BACKEND_DIRS.linux).sort(), [...PLATFORMS.linux.backends].sort());
  assert.deepEqual(Object.values(BACKEND_DIRS.win32).sort(), [...PLATFORMS.win.backends].sort());
  // electron-builder's own enum, not this file's idea of it.
  const { Arch } = require('electron-builder');
  assert.equal(backendDirFor('linux', Arch.x64), 'linux-amd64');
  assert.equal(backendDirFor('linux', Arch.arm64), 'linux-arm64');
  assert.throws(() => backendDirFor('darwin', Arch.universal), /no backend is built for darwin arch 4/);
});

test('a missing or mislabelled backend fails the build and removes nothing', (t) => {
  const only = packedApp(t, 'linux', X64, { 'linux-arm64': executable('linux-arm64') });
  assert.throws(() => keepOneBackend(only.context, { log: silent }), /no backend to run/);
  const empty = packedApp(t, 'linux', X64, { 'linux-amd64': null });
  assert.throws(() => keepOneBackend(empty.context, { log: silent }), /no backend to run/);
  const swapped = packedApp(t, 'win32', X64, {
    'win32-amd64': executable('win32-arm64'),
    'win32-arm64': executable('win32-amd64'),
  });
  assert.throws(() => keepOneBackend(swapped.context, { log: silent }), /not a win32-amd64 executable \(win32-arm64\)/);
  assert.equal(fs.readdirSync(swapped.server).length, 2);
});

test('only the PR smoke may package no backend', async (t) => {
  const { context } = packedApp(t, 'linux', X64, {});
  await assert.rejects(hook.default(context), /no backend to run/);
  await hook.allowNone(context);
  for (const config of ['electron-builder.js', 'electron-builder.dev.js', 'electron-builder.local.js']) {
    assert.equal(require(path.join(ELECTRON_DIR, config)).afterPack, 'build/one-backend.js', config);
  }
  assert.equal(require(path.join(ELECTRON_DIR, 'electron-builder.pr.js')).afterPack, hook.allowNone);
});

test("the .deb links the package architecture's backend", { skip: process.platform === 'win32' && 'a POSIX script' }, (t) => {
  const root = tempDir(t);
  const app = path.join(root, 'opt');
  const link = path.join(root, 'reliant');
  const script = path.join(root, 'postinst');
  fs.writeFileSync(
    script,
    fs
      .readFileSync(path.join(ELECTRON_DIR, 'build', 'deb-after-install.sh'), 'utf8')
      .replace('APP_DIR="/opt/Reliant"', `APP_DIR="${app}"`)
      .replace('LINK_TARGET="/usr/bin/reliant"', `LINK_TARGET="${link}"`),
  );
  const backend = (arch) => path.join(app, 'resources', 'server', `linux-${arch}`, 'reliant-backend');
  for (const arch of ['amd64', 'arm64']) {
    fs.mkdirSync(path.dirname(backend(arch)), { recursive: true });
    fs.writeFileSync(backend(arch), '', { mode: 0o755 });
  }
  const run = (arch) =>
    spawnSync('sh', [script], { env: { ...process.env, DPKG_MAINTSCRIPT_ARCH: arch }, encoding: 'utf8' });
  // Both present, as releases up to v1.90.0 left them; the second run replaces the link.
  for (const arch of ['arm64', 'amd64']) {
    assert.equal(run(arch).status, 0);
    assert.equal(fs.readlinkSync(link), backend(arch));
  }
  // No backend for this architecture: warn, never link the other one.
  fs.rmSync(link);
  fs.rmSync(backend('amd64'));
  const missing = run('amd64');
  assert.equal(missing.status, 0);
  assert.match(missing.stderr, /not found/);
  assert.equal(fs.existsSync(link), false);
});
