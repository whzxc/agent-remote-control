import { readFileSync, readdirSync, existsSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import postcss, { type Rule } from 'postcss';
import * as ts from 'typescript/ast';
import { API } from 'typescript/sync';
import { nearestToken } from './token-distance.ts';
import { featureOwner, inspectConsumers } from './check-ui-consumers.ts';

const root = fileURLToPath(new URL('../', import.meta.url));
const isShared = (file: string) => file.startsWith('ui/components/ui/') || file.startsWith('ui/components/kit/');
const tokenSheets = new Set(['ui/tokens.css', 'ui/styles/kit.css']);
const paint =
  /^(?:color|background(?:-.+)?|border(?!-collapse|-spacing).*|box-shadow|font(?:-.+)?|line-height|letter-spacing|text-shadow|text-decoration.*|fill|stroke(?:-width|-color)?)$/;
const references = (value: string) => [...value.matchAll(/var\(\s*(--[\w-]+)/g)].map((match) => match[1]);

export function inspectTokens(base = root, parts = inspectConsumers(base)) {
  const files = readdirSync(path.join(base, 'ui'), { encoding: 'utf8', recursive: true })
    .filter((file) => /\.(?:css|tsx?|svg)$/.test(file))
    .map((file) => `ui/${file.split(path.sep).join('/')}`);
  const declarationUses = new Map(),
    sharedPaint: { token: string; selector: string }[] = [],
    definitions = new Map(),
    usages = new Map(),
    localAliases = new Map(),
    paintTokens = new Set<string>();
  for (const file of ['design/tokens.css', 'ui/tokens.css']) {
    if (!existsSync(path.join(base, file))) continue;
    postcss.parse(readFileSync(path.join(base, file), 'utf8')).walkDecls((declaration) => {
      if (!declaration.prop.startsWith('--')) return;
      const token = declaration.prop;
      if (!definitions.has(token)) definitions.set(token, { file, token, values: [], consumers: new Set() });
      definitions.get(token).values.push(declaration.value);
    });
  }
  for (const file of files) {
    const text = readFileSync(path.join(base, file), 'utf8'),
      used = new Set();
    if (file.endsWith('.css')) {
      postcss.parse(text).walkDecls((declaration) => {
        if (declaration.prop.startsWith('--')) {
          if (!definitions.has(declaration.prop)) {
            const dependencies = localAliases.get(declaration.prop) ?? new Set();
            for (const token of references(declaration.value)) dependencies.add(token);
            localAliases.set(declaration.prop, dependencies);
          }
          if (!tokenSheets.has(file))
            for (const token of new Set(references(declaration.value))) {
              declarationUses.set(token, (declarationUses.get(token) ?? 0) + 1);
              used.add(token);
              if (isShared(file))
                sharedPaint.push({ token, selector: (declaration.parent as Rule | undefined)?.selector ?? '' });
            }
          return;
        }
        for (const token of new Set(references(declaration.value))) {
          if (!tokenSheets.has(file)) declarationUses.set(token, (declarationUses.get(token) ?? 0) + 1);
          used.add(token);
          if (paint.test(declaration.prop)) paintTokens.add(token);
          if (isShared(file))
            sharedPaint.push({ token, selector: (declaration.parent as Rule | undefined)?.selector ?? '' });
        }
      });
    } else {
      for (const token of references(text)) {
        used.add(token);
        paintTokens.add(token);
        declarationUses.set(token, (declarationUses.get(token) ?? 0) + 1);
      }
    }
    usages.set(file, used);
  }
  function include(token: string, owner: string, seen = new Set<string>()) {
    if (seen.has(token)) return;
    seen.add(token);
    const definition = definitions.get(token);
    if (!definition) {
      for (const dependency of localAliases.get(token) ?? []) include(dependency, owner, seen);
      return;
    }
    definition.consumers.add(owner);
    for (const value of definition.values) for (const dependency of references(value)) include(dependency, owner, seen);
  }
  for (const file of files.filter((file) => !isShared(file) && !tokenSheets.has(file))) {
    const owner = featureOwner(file.replace(/\.css$/, '.tsx')),
      seen = new Set();
    function visit(target: string) {
      if (seen.has(target)) return;
      seen.add(target);
      for (const token of usages.get(target) ?? []) include(token, owner);
    }
    visit(file);
  }
  using api = new API();
  const sharedBodies = new Map();
  for (const file of new Set(parts.map((part) => part.file))) {
    using source = api.createSourceFile(file, readFileSync(path.join(base, file), 'utf8'));
    const ast = source.sourceFile;
    for (const node of ast.statements) {
      if ((ts.isFunctionDeclaration(node) || ts.isClassDeclaration(node) || ts.isEnumDeclaration(node)) && node.name)
        sharedBodies.set(`${file}#${node.name.text}`, node.getText(ast));
      if (ts.isVariableStatement(node))
        for (const declaration of node.declarationList.declarations)
          sharedBodies.set(`${file}#${declaration.name.getText(ast)}`, declaration.getText(ast));
    }
  }
  for (const part of parts)
    for (const token of references(sharedBodies.get(`${part.file}#${part.local}`) ?? '')) {
      for (const owner of part.consumers) include(token, owner);
    }
  for (const { token, selector } of sharedPaint) {
    const classes = selector
      .split(',')
      .map((branch: string) => /\.([a-zA-Z_][\w-]*)/.exec(branch)?.[1] ?? /\[([\w-]+)/.exec(branch)?.[1])
      .filter((value): value is string => !!value);
    for (const part of parts) {
      const body = sharedBodies.get(`${part.file}#${part.local}`) ?? '';
      if (classes.some((name: string) => new RegExp(String.raw`(?<![\w-])${name}(?![\w-])`).test(body)))
        for (const owner of part.consumers) include(token, owner);
    }
  }
  const painted = new Set();
  function markPaint(token: string) {
    if (painted.has(token)) return;
    painted.add(token);
    const definition = definitions.get(token);
    if (!definition) {
      for (const dependency of localAliases.get(token) ?? []) markPaint(dependency);
      return;
    }
    definition.paint = true;
    for (const value of definition.values) for (const dependency of references(value)) markPaint(dependency);
  }
  for (const token of paintTokens) markPaint(token);
  return [...definitions.values()].map(({ consumers, ...row }) => ({
    ...row,
    consumers: [...consumers].sort((a, b) => a.localeCompare(b, 'en')),
    count: consumers.size,
    uses: declarationUses.get(row.token) ?? 0,
  }));
}

export function checkTokens(base = root, parts?: ReturnType<typeof inspectConsumers>) {
  const file = path.join(base, 'tooling/ui-token-allowlist.json');
  const exceptions = existsSync(file) ? JSON.parse(readFileSync(file, 'utf8')) : [];
  const allowed = new Map(),
    errors = [],
    used = new Set();
  for (const row of exceptions) {
    if (
      Object.keys(row).sort().join(',') !== 'file,reason,token' ||
      ![row.file, row.token, row.reason].every((value) => typeof value === 'string' && value.trim())
    )
      throw new Error('Every token exception requires exactly file, token and reason.');
    const key = `${row.file}#${row.token}`;
    if (allowed.has(key)) throw new Error(`Duplicate token exception: ${key}`);
    allowed.set(key, row);
  }
  const tokens = inspectTokens(base, parts);
  for (const row of tokens) {
    if (!row.paint) continue;
    const key = `${row.file}#${row.token}`;
    const numeric = [...row.token.matchAll(/(?:^|-)(\d+)(?=-|$)/g)].map((match) => Number(match[1]));
    const valueNamed = numeric.some((number) =>
      row.values.some((value: string) => new RegExp(`^${number}(?:px|rem|em|%|ms|s)?$`).test(value.trim())),
    );
    if (valueNamed) errors.push(`${key}: name encodes its literal value; use a semantic role.`);
    if (allowed.has(key)) {
      used.add(key);
      continue;
    }
    const nearest = nearestToken(row, tokens);
    if (nearest && !nearest.large && row.uses < 3)
      errors.push(
        `${key}: ${row.uses} declaration use(s); nearest ${nearest.token} differs by ${nearest.difference}; use that token for this small difference.`,
      );
  }
  for (const key of allowed.keys()) if (!used.has(key)) errors.push(`Stale token exception: ${key}`);
  return { tokens, exceptions: used.size, errors };
}
