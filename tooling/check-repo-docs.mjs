import { execFileSync } from 'node:child_process';
import { existsSync, readFileSync, statSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const root = fileURLToPath(new URL('../', import.meta.url));
const failures = [];

function trackedFiles(subpath = '') {
  const args = ['-C', root, 'ls-files', '-z', '--cached', '--others', '--exclude-standard'];
  if (subpath) args.push('--', subpath);
  return [...new Set(execFileSync('git', args, { encoding: 'utf8' }).split('\0').filter(Boolean))];
}

function stripFences(markdown) {
  return markdown.replace(/^```[\s\S]*?^```[ \t]*$/gm, '');
}

function headingSlugs(markdown) {
  const slugs = new Set();
  const counts = new Map();
  for (const line of stripFences(markdown).split(/\r?\n/)) {
    const match = /^#{1,6}\s+(.+?)\s*#*$/.exec(line);
    if (!match) continue;
    const base = match[1]
      .replace(/`([^`]+)`/g, '$1')
      .replace(/\[([^\]]+)\]\([^)]+\)/g, '$1')
      .trim()
      .toLowerCase()
      .replace(/[^\p{L}\p{N}\s-]/gu, '')
      .replace(/\s+/g, '-');
    const seen = counts.get(base) ?? 0;
    counts.set(base, seen + 1);
    slugs.add(seen === 0 ? base : `${base}-${seen}`);
  }
  return slugs;
}

const slugCache = new Map();
function getSlugs(absPath) {
  let cached = slugCache.get(absPath);
  if (!cached) {
    cached = headingSlugs(readFileSync(absPath, 'utf8'));
    slugCache.set(absPath, cached);
  }
  return cached;
}

const deps = execFileSync('go', ['list', '-deps', './cmd/arc'], {
  cwd: root,
  env: { ...process.env, CGO_ENABLED: '0' },
  encoding: 'utf8',
}).split(/\r?\n/);
for (const dep of deps) {
  if (dep.includes('github.com/egoist/mygo')) {
    failures.push(`cmd/arc must not import MyGo (${dep}).`);
  }
}

const allFiles = trackedFiles().filter(rel => existsSync(path.join(root, rel)));
const testFilePattern = /(?:_test\.go$|(?:^|\/)(?:tests|__tests__)\/|\.(?:test|spec)\.[cm]?[jt]sx?$)/;
for (const file of allFiles) {
  if (testFilePattern.test(file)) {
    failures.push(`${file}: persistent test files are forbidden without explicit user authorization.`);
  }
}

const englishOnlyPattern = /^(?:AGENTS\.md|skills\/.*\.md|docs\/reference\/.*\.md|design\/.*\.md)$/;
for (const file of allFiles) {
  if (!englishOnlyPattern.test(file)) continue;
  const text = readFileSync(path.join(root, file), 'utf8');
  if (/[\u4e00-\u9fff]/.test(text)) {
    failures.push(`${file}: English-only file must not contain CJK characters.`);
  }
}

const mdFiles = allFiles.filter(file => file.endsWith('.md'));
const linkPattern = /(?<!!)\[[^\]]*\]\(([^)\s]+)(?:\s+"[^"]*")?\)/g;
for (const rel of mdFiles) {
  const abs = path.join(root, rel);
  const clean = stripFences(readFileSync(abs, 'utf8'));
  for (const match of clean.matchAll(linkPattern)) {
    const target = match[1];
    if (/^(?:https?:|mailto:)/i.test(target)) continue;
    const [filePart, anchorPart] = target.split('#', 2);
    const resolved = filePart ? path.resolve(path.dirname(abs), filePart) : abs;
    if (!existsSync(resolved)) {
      failures.push(`${rel}: broken relative link -> ${target}`);
    } else if (anchorPart && resolved.endsWith('.md') && statSync(resolved).isFile()) {
      if (!getSlugs(resolved).has(decodeURIComponent(anchorPart).toLowerCase())) {
        failures.push(`${rel}: broken heading anchor #${anchorPart} in ${filePart || rel}`);
      }
    }
  }
}

const zhDocs = mdFiles.filter(file => file.startsWith('docs/zh-CN/')).map(file => file.slice('docs/zh-CN/'.length)).sort();
if (zhDocs.length) {
  const enDocs = mdFiles
    .filter(file => file.startsWith('docs/') && !file.startsWith('docs/zh-CN/') && !file.startsWith('docs/reference/'))
    .map(file => file.slice('docs/'.length))
    .sort();
  const zhSet = new Set(zhDocs);
  const enSet = new Set(enDocs);
  for (const doc of enDocs) if (!zhSet.has(doc)) failures.push(`docs/${doc}: missing Chinese pair docs/zh-CN/${doc}`);
  for (const doc of zhDocs) if (!enSet.has(doc)) failures.push(`docs/zh-CN/${doc}: missing English primary docs/${doc}`);
}

const toolsRefPath = path.join(root, 'docs/reference/tools.md');
if (existsSync(toolsRefPath)) {
  const bytes = statSync(toolsRefPath).size;
  if (bytes > 12000) {
    failures.push(`docs/reference/tools.md exceeds its 12,000-byte index budget (${bytes} B); keep live schemas in shared/core/catalog.json and guide.`);
  }
}

if (failures.length) {
  console.error(failures.join('\n'));
  process.exitCode = 1;
} else {
  console.log(`Repo docs & boundaries passed: ${mdFiles.length} markdown files, no MyGo in cmd/arc, English-only contracts, and zero test files.`);
}
