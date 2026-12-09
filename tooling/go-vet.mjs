import { execFileSync } from 'node:child_process';
import { existsSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { buildEnv } from './build-env.mjs';

const root = fileURLToPath(new URL('../', import.meta.url));
const excluded = new Set(['node_modules', 'vendor', 'third_party', 'third-party', 'testdata']);

export function repositoryGoFiles() {
  const files = execFileSync('git', ['ls-files', '--cached', '--others', '--exclude-standard', '-z', '--', '*.go'], {
    cwd: root,
    encoding: 'utf8',
  })
    .split('\0')
    .filter(Boolean);
  return files.filter((file) => {
    let directory = root;
    for (const name of file.split('/').slice(0, -1)) {
      directory = path.join(directory, name);
      if (excluded.has(name) || /^[._]/.test(name) || existsSync(path.join(directory, 'go.mod'))) return false;
    }
    return existsSync(path.join(root, file));
  });
}

export function vetGo() {
  const directories = [...new Set(repositoryGoFiles().map((file) => './' + path.posix.dirname(file)))];
  for (const [os, arch] of [
    ['darwin', 'arm64'],
    ['linux', 'amd64'],
    ['linux', 'arm64'],
    ['windows', 'amd64'],
  ]) {
    const env = { ...buildEnv(), GOOS: os, GOARCH: arch };
    for (const tag of ['', 'arcfixture']) {
      const tags = tag ? ['-tags', tag] : [];
      const format = '{{if or .GoFiles .CgoFiles .InvalidGoFiles}}{{.ImportPath}}{{end}}';
      const packages = execFileSync('go', ['list', '-e', '-f', format, ...tags, ...directories], {
        cwd: root,
        env,
        encoding: 'utf8',
      })
        .trim()
        .split(/\r?\n/)
        .filter(Boolean);
      if (!packages.length) throw new Error('No repository Go packages found.');
      console.log(`Go vet: ${os}/${arch} (${tag || 'default'})`);
      execFileSync('go', ['vet', ...tags, ...packages], { cwd: root, env, stdio: 'inherit' });
    }
  }
}
