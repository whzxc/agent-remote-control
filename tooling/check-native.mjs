import { execFileSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import { vetGo } from './go-vet.mjs';
import { enterHeavyBuild } from './heavy-build.mjs';

enterHeavyBuild();
const cwd = fileURLToPath(new URL('../', import.meta.url));
execFileSync(process.execPath, ['tooling/go-format.mjs'], { cwd, stdio: 'inherit' });
vetGo();
