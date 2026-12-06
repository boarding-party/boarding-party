// Tests the lines that connect an AI assistant to the project: `node --test 'internal/board/uitest/*.test.mjs'`.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { serverName, mcpSetups } from '../ui/assistants.js';

test('serverName: a short name from the project, safe in every config', () => {
  assert.equal(serverName('Shop Staging!'), 'boardingparty-shop-staging');
  assert.equal(serverName(''), 'boardingparty');
  assert.equal(serverName('ÄÖ'), 'boardingparty');
});

test('mcpSetups: every assistant runs boardingparty mcp for this project', () => {
  const s = mcpSetups('shop', { context: 'gke_a_b', namespace: 'shop-ns' });
  const n = 'boardingparty-shop';
  const byId = Object.fromEntries(s.map((x) => [x.id, x]));
  assert.deepEqual(Object.keys(byId), ['claude-code', 'claude-desktop', 'cursor', 'vscode', 'codex', 'windsurf']);
  assert.equal(byId['claude-code'].text, 'claude mcp add -s user boardingparty-shop -- boardingparty mcp --context gke_a_b -n shop-ns');
  assert.deepEqual(JSON.parse(byId.cursor.text), { mcpServers: { [n]: { command: 'boardingparty', args: ['mcp', '--context', 'gke_a_b', '-n', 'shop-ns'] } } });
  assert.deepEqual(JSON.parse(byId.vscode.text), { servers: { [n]: { type: 'stdio', command: 'boardingparty', args: ['mcp', '--context', 'gke_a_b', '-n', 'shop-ns'] } } });
  assert.equal(byId.codex.text, '[mcp_servers.boardingparty-shop]\ncommand = "boardingparty"\nargs = ["mcp", "--context", "gke_a_b", "-n", "shop-ns"]');
  for (const x of s) assert.ok(x.where, x.id + ' says where it goes');
});

test('mcpSetups: without a target the placeholders show', () => {
  const s = mcpSetups('shop', null);
  assert.equal(s[0].text, 'claude mcp add -s user boardingparty-shop -- boardingparty mcp --context <context> -n <namespace>');
});

test('mcpSetups: a context with spaces is quoted for the shell', () => {
  const s = mcpSetups('shop', { context: "my ctx", namespace: 'ns' });
  assert.equal(s[0].text, "claude mcp add -s user boardingparty-shop -- boardingparty mcp --context 'my ctx' -n ns");
});
