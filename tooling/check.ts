import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import type { ToolAnnotations } from '@modelcontextprotocol/sdk/types.js';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { AjvJsonSchemaValidator } from '@modelcontextprotocol/sdk/validation/ajv';
import { vetGo } from './go-vet.ts';

const cwd = fileURLToPath(new URL('../', import.meta.url));
const runNode = (args: readonly string[]) => execFileSync(process.execPath, args, { cwd, stdio: 'inherit' });
const read = (file: string | URL) => readFileSync(new URL(file, import.meta.url), 'utf8');
const json = (file: string) => JSON.parse(read(file));

function checkMcpSurface() {
  type Schema = Parameters<AjvJsonSchemaValidator['getValidator']>[0];
  type Operation = { name?: string; op?: string; inputSchema?: Schema };
  const catalog: {
    tools: (Operation & { name: string; annotations?: ToolAnnotations; outputSchema?: Schema })[];
    ops: Operation[];
  } = json('../shared/core/catalog.json');
  const notifications: {
    events: (Operation & { name: string; delivery: string; payloadSchema: Schema })[];
    ops: Operation[];
  } = json('../shared/core/notification-events.json');
  const frozen = json('./frozen-mcp-surface.json');
  const tools = catalog.tools
    .map(({ name, inputSchema, annotations, outputSchema }) => {
      assert.equal(outputSchema, undefined, `${name} must not advertise an output schema.`);
      return { name, inputSchema, annotations };
    })
    .sort((a, b) => a.name.localeCompare(b.name));
  const events = notifications.events.map(({ name, delivery, inputSchema, payloadSchema }) => ({
    name,
    delivery,
    inputSchema,
    payloadSchema,
  }));
  assert.deepEqual({ tools, events }, frozen, 'The frozen MCP tool or event surface changed.');

  const validator = new AjvJsonSchemaValidator();
  const operations: Operation[] = [...tools, ...events, ...catalog.ops, ...notifications.ops];
  for (const { name, op, inputSchema } of operations) {
    assert.ok(inputSchema, `${name ?? op} is missing its input schema.`);
    try {
      validator.getValidator(inputSchema);
    } catch (error) {
      throw new Error(`${name ?? op}: ${error instanceof Error ? error.message : String(error)}`, { cause: error });
    }
  }
  console.log(`Frozen MCP surface and ${operations.length} input schemas passed.`);
}

try {
  execFileSync(
    process.platform === 'win32' ? 'cmd.exe' : 'adg',
    process.platform === 'win32' ? ['/d', '/s', '/c', 'adg check --source-only'] : ['check', '--source-only'],
    { cwd, stdio: 'inherit' },
  );
  console.log('TypeScript: ui/');
  runNode(['node_modules/typescript/bin/tsc', '--noEmit', '-p', 'ui/tsconfig.json']);
  console.log('TypeScript: Node tooling and ADG');
  runNode(['node_modules/typescript/bin/tsc', '-p', 'tsconfig.node.json']);
  console.log('TypeScript: Vite, MyGo and browser fixtures');
  runNode(['node_modules/typescript/bin/tsc', '-p', 'tsconfig.json']);
  console.log('Vite+: formatting, lint, and types');
  runNode([fileURLToPath(import.meta.resolve('vite-plus/bin')), 'check']);
  vetGo();
  runNode(['tooling/go-format.ts']);
  console.log('Go formatting passed.');
  runNode(['tooling/check-ui-styles.ts']);
  checkMcpSurface();
  runNode(['tooling/check-repo-docs.ts']);
  const characters = Array.from(read('../AGENTS.md')).length;
  assert.ok(characters <= 6000, `AGENTS.md exceeds its 6,000 character budget (${characters}).`);
  console.log(`AGENTS.md: ${characters} of 6,000 characters.`);
} catch (error) {
  console.error(error instanceof Error ? error.message : String(error));
  process.exitCode = (error as { status?: number }).status || 1;
}
