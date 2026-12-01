import { execFileSync } from 'node:child_process';
import { repositoryGoFiles } from './go-vet.mjs';

const files = repositoryGoFiles();
let changed = '';
// Why: Chunk gofmt arguments to stay within Windows command-line argv length limits.
for (let i = 0; i < files.length; i += 100) {
  changed += execFileSync('gofmt', ['-l', ...files.slice(i, i + 100)], { encoding: 'utf8' });
}
if (changed) {
  console.error(`Run gofmt on these Go files:\n${changed.trimEnd()}`);
  process.exitCode = 1;
}
