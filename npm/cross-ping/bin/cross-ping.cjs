#!/usr/bin/env node
'use strict';

const { spawn } = require('node:child_process');
const { createHash } = require('node:crypto');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { optionalDependencies } = require('../package.json');

const target = process.platform + '/' + process.arch;
const system = process.platform === 'win32' ? 'windows' : process.platform;
const name = 'cross-ping-' + system + '-' + process.arch;
if (!optionalDependencies[name]) {
  console.error('Unsupported platform: ' + target + '.');
  process.exit(1);
}

function unavailable() {
  console.error('Reinstall cross-ping with optional dependencies for ' + target + '.');
  process.exitCode = 1;
}

function launch() {
  const manifest = require.resolve(name + '/package.json');
  const pkg = require(manifest);
  const filename = process.platform === 'win32' ? 'cross-ping.exe' : 'cross-ping';
  const native = path.join(path.dirname(manifest), 'bin', filename);
  if (pkg.name !== name || pkg.version !== optionalDependencies[name] ||
      createHash('sha256').update(fs.readFileSync(native)).digest('hex') !== pkg.sha256) {
    unavailable();
    return;
  }

  const child = spawn(native, process.argv.slice(2), { stdio: 'inherit', shell: false });
  const handlers = new Map();
  for (const signal of ['SIGINT', 'SIGTERM', 'SIGHUP']) {
    const forward = () => child.kill(signal);
    handlers.set(signal, forward);
    process.on(signal, forward);
  }
  child.once('error', unavailable);
  child.once('exit', (code, signal) => {
    for (const [name, handler] of handlers) process.removeListener(name, handler);
    if (!signal) {
      process.exitCode = code;
      return;
    }
    process.exitCode = 128 + os.constants.signals[signal];
    if (process.platform !== 'win32') process.kill(process.pid, signal);
  });
}

try {
  launch();
} catch {
  unavailable();
}
