import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { AjvJsonSchemaValidator } from '@modelcontextprotocol/sdk/validation/ajv';
import { vetGo } from './go-vet.mjs';

const cwd = fileURLToPath(new URL('../', import.meta.url));
const runNode = (args) => execFileSync(process.execPath, args, { cwd, stdio: 'inherit' });
const read = (file) => readFileSync(new URL(file, import.meta.url), 'utf8');
const json = (file) => JSON.parse(read(file));

function checkMcpSurface() {
  const catalog = json('../shared/core/catalog.json');
  const notifications = json('../shared/core/notification-events.json');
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
  const operations = [...tools, ...events, ...catalog.ops, ...notifications.ops];
  for (const { name, op, inputSchema } of operations) {
    assert.ok(inputSchema, `${name ?? op} is missing its input schema.`);
    try {
      validator.getValidator(inputSchema);
    } catch (error) {
      throw new Error(`${name ?? op}: ${error.message}`, { cause: error });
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
  console.log('Vite+: formatting, lint, and types');
  runNode([fileURLToPath(import.meta.resolve('vite-plus/bin')), 'check']);
  vetGo();
  runNode(['tooling/go-format.mjs']);
  console.log('Go formatting passed.');
  runNode(['tooling/check-ui-styles.mjs']);
  checkMcpSurface();
  runNode(['tooling/check-repo-docs.mjs']);
  const characters = Array.from(read('../AGENTS.md')).length;
  assert.ok(characters <= 6000, `AGENTS.md exceeds its 6,000 character budget (${characters}).`);
  console.log(`AGENTS.md: ${characters} of 6,000 characters.`);
} catch (error) {
  console.error(error.message);
  process.exitCode = error.status || 1;
}
