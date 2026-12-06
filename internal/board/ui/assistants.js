// The lines that connect an AI assistant to this project's MCP server: the
// CLI's `boardingparty mcp` for the director's context and namespace, in
// each assistant's own config shape.

// serverName is the MCP server's name in the assistant: boardingparty- and
// the project's name as a short slug, so it reads as this tool's.
export function serverName(project) {
  const s = String(project || '').toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 40);
  return s ? 'boardingparty-' + s : 'boardingparty';
}

// shellWord quotes a word for a POSIX shell when it needs it.
function shellWord(w) {
  return /^[A-Za-z0-9_@%+=:,./<>-]+$/.test(w) ? w : `'${w.replace(/'/g, `'\\''`)}'`;
}

// mcpSetups returns, per assistant, where the setup goes and its text.
// target is {context, namespace}, or null when the board doesn't know it.
export function mcpSetups(project, target) {
  const name = serverName(project);
  const args = ['mcp', '--context', (target && target.context) || '<context>', '-n', (target && target.namespace) || '<namespace>'];
  const servers = (extra) => JSON.stringify({ [extra.key]: { [name]: { ...extra.more, command: 'boardingparty', args } } }, null, 2);
  const mcpServers = servers({ key: 'mcpServers', more: {} });
  return [
    { id: 'claude-code', label: 'Claude Code', where: 'Run in a terminal. -s user makes it work in every folder, not only the one you run it in:', text: ['claude', 'mcp', 'add', '-s', 'user', name, '--', 'boardingparty', ...args].map(shellWord).join(' ') },
    { id: 'claude-desktop', label: 'Claude Desktop', where: 'Add to claude_desktop_config.json (Settings, Developer, Edit config). If Claude can\'t find boardingparty, put its full path (which boardingparty) as the command.', text: mcpServers },
    { id: 'cursor', label: 'Cursor', where: 'Add to ~/.cursor/mcp.json, or .cursor/mcp.json in a project:', text: mcpServers },
    { id: 'vscode', label: 'VS Code', where: 'Add to .vscode/mcp.json in your workspace:', text: servers({ key: 'servers', more: { type: 'stdio' } }) },
    { id: 'codex', label: 'Codex', where: 'Add to ~/.codex/config.toml:', text: `[mcp_servers.${name}]\ncommand = "boardingparty"\nargs = [${args.map((a) => JSON.stringify(a)).join(', ')}]` },
    { id: 'windsurf', label: 'Windsurf', where: 'Add to ~/.codeium/windsurf/mcp_config.json:', text: mcpServers },
  ];
}
