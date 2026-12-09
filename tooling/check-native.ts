import { execFileSync } from 'node:child_process';
import { fileURLToPath } from 'node:url';
import { vetGo } from './go-vet.ts';
import { enterHeavyBuild } from './heavy-build.ts';

enterHeavyBuild();
const cwd = fileURLToPath(new URL('../', import.meta.url));
execFileSync(process.execPath, ['tooling/go-format.ts'], { cwd, stdio: 'inherit' });
vetGo();
