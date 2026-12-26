// one-backend.js — the afterPack hook that leaves each packaged app with the one
// backend it can run.
//
// extraResources copies resources/server whole, and a release packages both
// architectures from one checkout, so every installer used to carry the other
// architecture's ~400 MB backend too: a third of the download, never executed by
// the app. It also broke the CLI. The .deb and NSIS hooks looked for the arm64
// backend first, found it on x64 machines, and put it on $PATH as `reliant`.
//
// electron-builder runs afterPack once per architecture, on the unpacked app,
// before it flips the fuses and signs. So the signature, the notarization and
// every installer made from the app cover exactly what is left here.
//
// A backend that is missing, or built for another platform or architecture (read
// from its header, so a mixed-up download is caught too), fails the build. The
// one exception is a config that may package no backend at all
// (electron-builder.pr.js, the PR smoke), which says so by using `allowNone`.

const fs = require('node:fs');
const path = require('node:path');

// electron-builder's Arch enum (builder-util), by value.
const ARCH_NAMES = { 1: 'x64', 3: 'arm64' };

// The directory under resources/server each app runs its backend from: the same
// names src/backend-manager.js and src/cli-installer.js resolve at run time.
const BACKEND_DIRS = {
  darwin: { x64: 'mac-x64', arm64: 'mac-arm64' },
  linux: { x64: 'linux-amd64', arm64: 'linux-arm64' },
  win32: { x64: 'win32-amd64', arm64: 'win32-arm64' },
};

/** The backend directory name for an electron-builder platform and arch. */
function backendDirFor(electronPlatformName, arch) {
  const dir = BACKEND_DIRS[electronPlatformName]?.[ARCH_NAMES[arch]];
  if (!dir) {
    throw new Error(`one-backend: no backend is built for ${electronPlatformName} arch ${ARCH_NAMES[arch] ?? arch}`);
  }
  return dir;
}

/** The backend directory name an executable belongs in, from its ELF, Mach-O or PE header; null if unknown. */
function backendDirOf(file) {
  const head = Buffer.alloc(4096);
  const fd = fs.openSync(file, 'r');
  try {
    fs.readSync(fd, head, 0, head.length, 0);
  } finally {
    fs.closeSync(fd);
  }
  if (head.readUInt32BE(0) === 0x7f454c46) {
    return { 0x3e: 'linux-amd64', 0xb7: 'linux-arm64' }[head.readUInt16LE(18)] ?? null;
  }
  if (head.readUInt32LE(0) === 0xfeedfacf) {
    return { 0x01000007: 'mac-x64', 0x0100000c: 'mac-arm64' }[head.readUInt32LE(4)] ?? null;
  }
  const pe = head.readUInt32LE(0x3c);
  if (head.toString('latin1', 0, 2) === 'MZ' && pe + 6 <= head.length && head.toString('latin1', pe, pe + 4) === 'PE\0\0') {
    return { 0x8664: 'win32-amd64', 0xaa64: 'win32-arm64' }[head.readUInt16LE(pe + 4)] ?? null;
  }
  return null;
}

/** Contents/Resources of the .app on macOS, resources/ elsewhere. */
function resourcesDir({ appOutDir, electronPlatformName, packager }) {
  return electronPlatformName === 'darwin'
    ? path.join(appOutDir, `${packager.appInfo.productFilename}.app`, 'Contents', 'Resources')
    : path.join(appOutDir, 'resources');
}

/** Removes every backend but the packaged architecture's; returns the names removed. */
function keepOneBackend(context, { allowNone = false, log = console } = {}) {
  const keep = backendDirFor(context.electronPlatformName, context.arch);
  const serverDir = path.join(resourcesDir(context), 'server');
  const present = fs.existsSync(serverDir) ? fs.readdirSync(serverDir) : [];
  if (present.length === 0 && allowNone) return [];

  const exe = context.electronPlatformName === 'win32' ? 'reliant-backend.exe' : 'reliant-backend';
  const backend = path.join(serverDir, keep, exe);
  if (!fs.existsSync(backend)) {
    throw new Error(`one-backend: the packaged app has no backend to run: ${backend} is missing`);
  }
  const built = backendDirOf(backend);
  if (built !== keep) {
    throw new Error(`one-backend: ${backend} is not a ${keep} executable (${built ?? 'unknown format'})`);
  }
  const removed = present.filter((name) => name !== keep);
  for (const name of removed) fs.rmSync(path.join(serverDir, name), { recursive: true, force: true });
  log.log(`one-backend: kept ${keep}${removed.length > 0 ? `, removed ${removed.join(', ')}` : ''}`);
  return removed;
}

exports.default = async function afterPack(context) {
  keepOneBackend(context);
};
exports.allowNone = async function afterPackAllowingNone(context) {
  keepOneBackend(context, { allowNone: true });
};
exports.BACKEND_DIRS = BACKEND_DIRS;
exports.backendDirFor = backendDirFor;
exports.backendDirOf = backendDirOf;
exports.keepOneBackend = keepOneBackend;
