import { execFileSync } from 'node:child_process';
import { existsSync, readFileSync } from 'node:fs';
import path from 'node:path';
import ts from 'typescript';

const javascriptSuppression = /eslint-disable(?:-next-line|-line)?|@ts-(?:ignore|expect-error|nocheck)/;
const directive = new RegExp(`^[\\t /*]*(${javascriptSuppression.source})(?=[\\s*/:]|$)`, 'm');

function javascriptSuppressions(file, text) {
  if (!javascriptSuppression.test(text)) return [];
  const source = ts.createSourceFile(file, text, ts.ScriptTarget.Latest, false);
  const found = new Map();

  function visit(node) {
    const start = node.getFullStart();
    const tokenStart = node.getStart(source);
    for (const ranges of [ts.getLeadingCommentRanges(text, start), ts.getTrailingCommentRanges(text, start)]) {
      for (const range of ranges ?? []) {
        if (range.end > tokenStart || found.has(range.pos)) continue;
        const match = directive.exec(text.slice(range.pos, range.end));
        if (match) found.set(range.pos, match[1]);
      }
    }
    for (const child of node.getChildren(source)) visit(child);
  }

  visit(source);
  return [...found].sort(([first], [second]) => first - second).map(([offset, name]) => {
    const line = source.getLineAndCharacterOfPosition(offset).line + 1;
    return { line, name };
  });
}

function goSuppressions(text) {
  if (!text.includes('nolint')) return [];
  const literalsOrComments = /`[^`]*`|"(?:\\[\s\S]|[^"\\\r\n])*"|'(?:\\[\s\S]|[^'\\\r\n])*'|\/\*[\s\S]*?\*\/|(\/\/[^\r\n]*)/g;
  return [...text.matchAll(literalsOrComments)]
    .filter(match => /^\/\/[\t ]*nolint(?=[:\s]|$)/.test(match[1] ?? ''))
    .map(match => ({ line: text.slice(0, match.index).split('\n').length, name: '//nolint' }));
}

export function checkSourceDirectives(root) {
  const extensions = ['go', 'js', 'jsx', 'mjs', 'cjs', 'ts', 'tsx', 'mts', 'cts'];
  const files = execFileSync('git', ['ls-files', '--cached', '--others', '--exclude-standard', '-z', '--',
    ...extensions.map(extension => `*.${extension}`), ':(exclude)behavior/**'], { cwd: root, encoding: 'utf8' })
    .split('\0').filter(Boolean);
  let scanned = 0;
  const errors = [];
  for (const file of new Set(files)) {
    const absolute = path.join(root, file);
    if (!existsSync(absolute)) continue;
    scanned++;
    const text = readFileSync(absolute, 'utf8');
    const suppressions = file.endsWith('.go') ? goSuppressions(text) : javascriptSuppressions(file, text);
    for (const { line, name } of suppressions) errors.push(`${file}:${line}: remove suppression directive ${name}.`);
  }
  if (errors.length) throw new Error(errors.join('\n'));
  console.log(`Source suppression policy passed (${scanned} Go, JS and TS files).`);
}
