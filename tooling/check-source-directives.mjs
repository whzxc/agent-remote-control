import { execFileSync } from 'node:child_process';
import { existsSync, readFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import ts from 'typescript';

const typescriptSuppression = /@ts-(?:ignore|expect-error|nocheck)/gi;
const eslintSuppressions = new Set(['eslint-disable', 'eslint-disable-next-line', 'eslint-disable-line']);
const goScanner = fileURLToPath(new URL('./source-directives/main.go', import.meta.url));

function javascriptSuppressions(file, text) {
  // Why: TypeScript's scanner recognizes line suppressions case-sensitively. Preserve offsets while enforcing ARC's case-insensitive policy.
  const normalized = text.replace(typescriptSuppression, name => name.toLowerCase());
  if (!normalized.includes('@ts-') && !text.includes('eslint-disable')) return [];
  const source = ts.createSourceFile(file, normalized, ts.ScriptTarget.Latest, false);
  const findings = new Map();
  for (const { range, type } of source.commentDirectives ?? []) {
    findings.set(range.pos, type === ts.CommentDirectiveType.Ignore ? '@ts-ignore' : '@ts-expect-error');
  }
  const noCheck = source.pragmas.get('ts-nocheck') ?? [];
  for (const { range } of [noCheck].flat()) findings.set(range.pos, '@ts-nocheck');

  if (text.includes('eslint-disable')) {
    function visit(node) {
      const start = node.getFullStart();
      const tokenStart = node.getStart(source);
      for (const ranges of [ts.getLeadingCommentRanges(text, start), ts.getTrailingCommentRanges(text, start)]) {
        for (const { pos, end, kind } of ranges ?? []) {
          if (end > tokenStart || findings.has(pos)) continue;
          const block = kind === ts.SyntaxKind.MultiLineCommentTrivia;
          const comment = text.slice(pos + 2, block ? end - 2 : end);
          const [name] = comment.trimStart().split(/\s/, 1);
          if (!eslintSuppressions.has(name) || (name === 'eslint-disable' && !block)) continue;
          if (name === 'eslint-disable-line' && /[\r\n\u2028\u2029]/.test(comment)) continue;
          findings.set(pos, name);
        }
      }
      for (const child of node.getChildren(source)) visit(child);
    }
    visit(source);
  }

  return [...findings].sort(([first], [second]) => first - second).map(([offset, name]) => {
    const line = source.getLineAndCharacterOfPosition(offset).line + 1;
    return `${file}:${line}: remove suppression directive ${name}.`;
  });
}

export function checkSourceDirectives(root) {
  const extensions = ['go', 'js', 'jsx', 'mjs', 'cjs', 'ts', 'tsx', 'mts', 'cts'];
  const files = execFileSync('git', ['ls-files', '--cached', '--others', '--exclude-standard', '-z', '--',
    ...extensions.map(extension => `*.${extension}`), ':(exclude)behavior/**'], { cwd: root, encoding: 'utf8' })
    .split('\0').filter(Boolean).map(file => file.split(path.sep).join('/'));
  const sources = [...new Set(files)].filter(file => existsSync(path.join(root, file)));
  const goFiles = [];
  const errors = [];
  for (const file of sources) {
    if (file.endsWith('.go')) goFiles.push(file);
    else errors.push(...javascriptSuppressions(file, readFileSync(path.join(root, file), 'utf8')));
  }
  if (goFiles.length) {
    const result = execFileSync('go', ['run', goScanner], { cwd: root, input: goFiles.join('\0'), encoding: 'utf8' }).trimEnd();
    if (result) errors.push(result);
  }
  if (errors.length) throw new Error(errors.join('\n'));
  console.log(`Source suppression policy passed (${sources.length} Go, JS and TS files).`);
}
