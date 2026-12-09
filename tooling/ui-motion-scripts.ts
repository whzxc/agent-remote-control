import path from 'node:path';
import * as ts from 'typescript/ast';
import { API, JsxEmit } from 'typescript/sync';

const kebab = (name: string) =>
  name.startsWith('--')
    ? name
    : name
        .replace(/^Webkit(?=[A-Z])/, '')
        .replace(/[A-Z]/g, (c: string) => '-' + c.toLowerCase())
        .replace(/^-/, '');
const text = (node: ts.Node | undefined): string | undefined =>
  node && 'text' in node && typeof node.text === 'string' ? node.text : undefined;
const propertyName = (node: ts.PropertyName) => text(ts.isComputedPropertyName(node) ? node.expression : node);
const jsxAttribute = (attribute: ts.JsxAttributeLike, name: string): attribute is ts.JsxAttribute =>
  ts.isJsxAttribute(attribute) && text(attribute.name) === name;

function importSource(node: ts.Node | undefined) {
  while (node && !ts.isImportDeclaration(node)) node = node.parent;
  return node ? text(node.moduleSpecifier) : undefined;
}
function unwrap(node: ts.Node | undefined) {
  while (
    node &&
    (ts.isParenthesizedExpression(node) ||
      ts.isAsExpression(node) ||
      ts.isSatisfiesExpression(node) ||
      ts.isNonNullExpression(node) ||
      ts.isAssertionExpression(node))
  )
    node = node.expression;
  return node;
}

export function inspectMotionScripts(base: string, files: string[]) {
  const sources = files.filter((file: string) => /\.[cm]?[jt]sx?$/.test(file) && !file.endsWith('.d.ts'));
  using api = new API();
  using snapshot = api.createSnapshot({
    createPrograms: [
      {
        rootFiles: sources.map((file) => path.join(base, file)),
        compilerOptions: { noLib: true, noResolve: true, types: [], allowJs: true, jsx: JsxEmit.Preserve },
      },
    ],
  });
  const [program] = snapshot.operation.createdPrograms!;
  const { checker } = snapshot.getProject(program.id)!;
  const rows: { file: string; line: number; selector: string; property: string; value: string; issues?: string[] }[] =
    [];
  function declaration(node: ts.Node) {
    const symbol = checker.getSymbolAtLocation(node);
    return (symbol?.valueDeclaration ?? symbol?.declarations?.[0])?.resolve();
  }
  function resolve(node: ts.Node | undefined, seen = new Set<ts.Node>()): ts.Node | undefined {
    node = unwrap(node);
    if (!node || !ts.isIdentifier(node) || seen.has(node)) return node;
    const variable = declaration(node);
    if (!variable || !ts.isVariableDeclaration(variable) || !(variable.parent.flags & ts.NodeFlags.Const)) return node;
    return resolve(variable.initializer, seen.add(node));
  }
  function imported(node: ts.Node | undefined): { name?: string; source?: string } {
    if (!node) return {};
    const part = ts.isPropertyAccessExpression(node) ? node.expression : node;
    const spec = declaration(part);
    if (!spec) return {};
    if (ts.isImportSpecifier(spec)) return { name: (spec.propertyName ?? spec.name).text, source: importSource(spec) };
    if (ts.isNamespaceImport(spec))
      return { name: ts.isPropertyAccessExpression(node) ? node.name.text : undefined, source: importSource(spec) };
    return {};
  }
  for (const file of sources) {
    const ast = program.getSourceFile(path.join(base, file));
    if (!ast) throw new Error(`Missing source file: ${file}`);
    function tokenCall(node: ts.Node | undefined) {
      if (!node || !ts.isCallExpression(node)) return false;
      const { name, source } = imported(node.expression);
      return (
        name === 'motionTransition' &&
        source !== undefined &&
        path.posix.normalize(path.posix.join(path.posix.dirname(file), source)).replace(/\.ts$/, '') ===
          'ui/motion/tokens'
      );
    }
    function tokenField(node: ts.Node | undefined, field: string): boolean {
      node = resolve(node);
      if (!node) return false;
      if (ts.isConditionalExpression(node))
        return tokenField(node.whenTrue, field) && tokenField(node.whenFalse, field);
      return (
        (field === 'duration' && ts.isNumericLiteral(node) && Number(node.text) === 0) ||
        (ts.isPropertyAccessExpression(node) && node.name.text === field && tokenCall(resolve(node.expression)))
      );
    }
    function options(node: ts.Node | undefined): boolean {
      node = resolve(node);
      if (!node) return false;
      if (ts.isConditionalExpression(node)) return options(node.whenTrue) && options(node.whenFalse);
      if (tokenCall(node)) return true;
      if (!ts.isObjectLiteralExpression(node)) return false;
      let time = false,
        ease = false,
        instant = false;
      for (const prop of node.properties) {
        if (ts.isSpreadAssignment(prop)) {
          if (!tokenCall(resolve(prop.expression))) return false;
          time = ease = true;
          continue;
        }
        const value = ts.isShorthandPropertyAssignment(prop)
          ? prop.name
          : ts.isPropertyAssignment(prop)
            ? prop.initializer
            : undefined;
        const field = propertyName(prop.name);
        if (field === 'duration') {
          if (!tokenField(value, field)) return false;
          time = true;
          instant = text(resolve(value)) === '0';
        } else if (field === 'ease') {
          if (!tokenField(value, field)) return false;
          ease = true;
        } else if (field === 'delay' || field === 'repeatDelay') {
          if (!tokenField(value, 'duration')) return false;
        } else if (field === 'repeat' && ts.isNumericLiteral(resolve(value) ?? prop)) continue;
        else if (field === 'repeatType' && ['loop', 'reverse', 'mirror'].includes(text(resolve(value)) ?? '')) continue;
        else if (field === 'type' && text(resolve(value)) === 'tween') continue;
        else return false;
      }
      return time && (instant || ease);
    }
    function record(node: ts.Node, selector: string, property: string, value: string, issues?: string[]) {
      rows.push({
        file,
        line: ast!.getLineAndCharacterOfPosition(node.getStart()).line + 1,
        selector,
        property,
        value,
        issues,
      });
    }
    function css(node: ts.Node, name: string | undefined, expr: ts.Node | undefined) {
      if (typeof name !== 'string' || !expr) return;
      const prop = kebab(name);
      if (!/^(?:animation|transition)(?:-|$)/.test(prop) && !name.startsWith('--')) return;
      let ancestor = node.parent;
      while (ancestor && !ts.isJsxOpeningElement(ancestor) && !ts.isJsxSelfClosingElement(ancestor))
        ancestor = ancestor.parent;
      const cls = ancestor?.attributes.properties.find((a): a is ts.JsxAttribute =>
        jsxAttribute(a, 'className'),
      )?.initializer;
      const staticClass =
        cls &&
        (ts.isStringLiteral(cls)
          ? cls.text
          : ts.isJsxExpression(cls) && cls.expression && ts.isTemplateExpression(cls.expression)
            ? cls.expression.head.text.replace(/[^\s]*$/, '').trim()
            : '');
      const selector = staticClass
        ? '.' + staticClass.trim().split(/\s+/).join('.')
        : (ancestor?.tagName.getText() ?? '<style>');
      const value = resolve(expr);
      record(
        node,
        selector,
        name.startsWith('--') ? name : prop,
        value && ts.isStringTextContainingNode(value) ? value.text : expr.getText(),
      );
    }
    const invalid = ['use motionTransition() for duration and easing, or an instant transition'];
    function timing(node: ts.Node, target: string, expr?: ts.Node) {
      record(node, target, 'transition', expr?.getText() ?? '(implicit)', options(expr) ? [] : invalid);
    }
    function webEase(value: ts.Node | undefined) {
      if (!value || !ts.isCallExpression(value)) return false;
      const call =
        ts.isPropertyAccessExpression(value.expression) && value.expression.name.text === 'trim'
          ? value.expression.expression
          : value;
      return (
        ts.isCallExpression(call) &&
        ts.isPropertyAccessExpression(call.expression) &&
        call.expression.name.text === 'getPropertyValue' &&
        ts.isCallExpression(call.expression.expression) &&
        call.expression.expression.expression.getText() === 'getComputedStyle' &&
        /^--ease-(enter|exit|running)$/.test(text(call.arguments[0]) ?? '')
      );
    }
    function webTiming(node: ts.Node, target: string, expr?: ts.Node) {
      const value = resolve(expr);
      const fields = value && ts.isObjectLiteralExpression(value) ? value.properties : [];
      const milliseconds = (item: ts.Node | undefined) => {
        item = resolve(item);
        return (
          item &&
          ((ts.isNumericLiteral(item) && Number(item.text) === 0) ||
            (ts.isBinaryExpression(item) &&
              item.operatorToken.kind === ts.SyntaxKind.AsteriskToken &&
              tokenField(item.left, 'duration') &&
              text(resolve(item.right)) === '1000'))
        );
      };
      let time = milliseconds(value),
        ease = time && text(value) === '0';
      for (const field of fields) {
        const v = resolve(ts.isPropertyAssignment(field) ? field.initializer : undefined);
        if (!ts.isPropertyAssignment(field) || !v) {
          time = false;
          break;
        }
        const name = propertyName(field.name);
        if (name === 'duration') {
          time = milliseconds(v);
          if (text(v) === '0') ease = true;
        } else if (name === 'easing') {
          ease = webEase(v);
        } else if (name === 'delay' || name === 'endDelay') {
          if (!milliseconds(v)) {
            time = false;
            break;
          }
        } else if (name === 'iterations' && v.getText() === 'Infinity') {
          time = false;
          break;
        }
      }
      record(
        node,
        target,
        'options',
        value?.getText() ?? '(implicit)',
        time && ease ? [] : ['Web Animations requires token-derived milliseconds and easing or instant timing'],
      );
    }
    function inspectFrame(node: ts.CallExpression) {
      let callback = node.parent;
      while (callback && !ts.isFunctionLike(callback)) callback = callback.parent;
      let owner: ts.Node | undefined = callback;
      if (owner && !ts.isFunctionDeclaration(owner)) {
        owner = owner.parent;
        if (owner && ts.isCallExpression(owner)) owner = owner.parent;
        if (!owner || !ts.isVariableDeclaration(owner)) return;
      }
      if (
        !owner ||
        !(ts.isFunctionDeclaration(owner) || ts.isVariableDeclaration(owner)) ||
        !owner.name ||
        !ts.isIdentifier(owner.name)
      )
        return;
      const target = node.arguments[0];
      if (!target) return;
      function invokesOwner(expr: ts.Node) {
        if (ts.isIdentifier(expr)) return declaration(expr) === owner;
        if (ts.isPropertyAccessExpression(expr) && expr.name.text === 'current') {
          const ref = resolve(expr.expression);
          return (
            ref &&
            ts.isCallExpression(ref) &&
            ref.expression.getText() === 'useRef' &&
            ref.arguments[0] &&
            ts.isIdentifier(ref.arguments[0]) &&
            declaration(ref.arguments[0]) === owner
          );
        }
        return false;
      }
      function callsOwner(child: ts.Node): boolean | undefined {
        return (ts.isCallExpression(child) && invokesOwner(child.expression)) || child.forEachChild(callsOwner);
      }
      if (!invokesOwner(target) && !callsOwner(target)) return;
      const selector = owner.name.text;
      const topology =
        (file === 'ui/topology/Topology.tsx' && selector === 'tick') ||
        (file === 'ui/components/ui/NodeCapsule.tsx' && selector === 'step');
      record(
        node,
        selector,
        'requestAnimationFrame',
        target.getText(),
        topology ? [] : ['recurring frame interpolation requires the topology animator or named artwork'],
      );
    }
    function visit(node: ts.Node) {
      if (ts.isPropertyAssignment(node) || ts.isShorthandPropertyAssignment(node)) {
        const name = propertyName(node.name),
          value = ts.isPropertyAssignment(node) ? node.initializer : node.name;
        if (
          name === 'transition' &&
          (ts.isObjectLiteralExpression(resolve(value) ?? value) || tokenCall(resolve(value)))
        )
          timing(node, '<motion options>', value);
        else css(node, name, value);
        if (name === 'easing' && node.parent?.parent && ts.isArrayLiteralExpression(node.parent.parent)) {
          record(
            node,
            '<keyframe>',
            'easing',
            value.getText(),
            webEase(resolve(value)) ? [] : ['per-keyframe easing requires a token'],
          );
        }
      }
      if (ts.isJsxOpeningElement(node) || ts.isJsxSelfClosingElement(node)) {
        const props = node.attributes.properties;
        const transition = props.find((p): p is ts.JsxAttribute => jsxAttribute(p, 'transition'));
        const tag = node.tagName.getText();
        const component = imported(
          ts.isPropertyAccessExpression(node.tagName) ? node.tagName.expression : node.tagName,
        );
        if (
          transition ||
          (component.source === 'motion/react' &&
            props.some((p) =>
              ['animate', 'layout', 'exit', 'whileHover', 'whileTap', 'whileDrag'].includes(
                ts.isJsxAttribute(p) ? (text(p.name) ?? '') : '',
              ),
            ))
        ) {
          timing(
            transition ?? node,
            tag,
            transition?.initializer && ts.isJsxExpression(transition.initializer)
              ? transition.initializer.expression
              : undefined,
          );
        }
      }
      if (ts.isBinaryExpression(node) && node.operatorToken.kind === ts.SyntaxKind.EqualsToken) {
        const lhs = node.left;
        if (ts.isPropertyAccessExpression(lhs) || ts.isElementAccessExpression(lhs))
          css(node, ts.isPropertyAccessExpression(lhs) ? lhs.name.text : text(lhs.argumentExpression), node.right);
      }
      if (ts.isCallExpression(node)) {
        const expr = resolve(node.expression),
          callee = imported(expr);
        if (
          expr &&
          (text(expr) === 'requestAnimationFrame' ||
            (ts.isPropertyAccessExpression(expr) && expr.name.text === 'requestAnimationFrame'))
        )
          inspectFrame(node);
        if (callee.name === 'animate' && ['motion', 'motion/react'].includes(callee.source ?? '')) {
          timing(node, `animate(${node.arguments[0]?.getText() ?? ''})`, node.arguments[2]);
        } else if (ts.isPropertyAccessExpression(node.expression)) {
          if (node.expression.name.text === 'setProperty') css(node, text(node.arguments[0]), node.arguments[1]);
          if (node.expression.name.text === 'animate') webTiming(node, 'Element.animate()', node.arguments[1]);
        }
      }
      if (ts.isNewExpression(node) && node.expression.getText() === 'KeyframeEffect')
        webTiming(node, 'KeyframeEffect', node.arguments?.[2]);
      node.forEachChild(visit);
    }
    visit(ast);
  }
  return rows;
}
