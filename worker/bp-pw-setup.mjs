// bp-pw-setup writes the run's Playwright MCP config: the base config
// (pw-config.json) with the browser context for the persona's device and
// accessibility settings and the project's language and time zone, and an
// init page that applies the persona's
// eyesight to every tab. It also records the settings, so bp-replay --self
// renders the journey the same way.
//
//   bp-pw-setup --out=DIR [--base=FILE] [--device=KEY] [--assistive=KEY] [--vision=KEY] [--display=KEY]
//               [--locale=TAG] [--timezone=ZONE] [--secrets=FILE]
//
// FILE (from bp-browser) holds the persona's secrets, {"BP_LOGIN_PASSWORD":
// "..."}: they go into the config, where browser_type and browser_fill_form
// type a secret's value when given its name and hide it in what they return.
// The config is then owner-only, and the settings file never has them. The
// file's httpCredentials, the answer to the site's basic auth, goes into the
// browser context (siteCredentials).
//
// Writes DIR/pw-config.json, DIR/settings.json, DIR/env.sh (the language
// environment bp-browser starts Playwright MCP in) and, for an eyesight
// setting, DIR/bp-vision.cjs. Prints nothing on stdout.
import { chmodSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { createRequire } from 'node:module';
import { join } from 'node:path';
import { contextOptions, visionType, localeEnv, siteCredentials, SETTINGS } from './bp-a11y.mjs';

const opt = {};
for (const a of process.argv.slice(2)) {
  const m = /^--([a-z]+)=(.*)$/.exec(a);
  if (m) opt[m[1]] = m[2];
}
if (!opt.out) { console.error('bp-pw-setup: --out is required'); process.exit(2); }

const require = createRequire(process.env.BP_PW_ROOT || '/usr/lib/node_modules/@playwright/mcp/');
const { devices } = require('playwright-core');

let cfg = {};
try { cfg = JSON.parse(readFileSync(opt.base || '/opt/bp/pw-config.json', 'utf8')); } catch (e) { console.error('bp-pw-setup: no base config:', e.message); }
const settings = Object.fromEntries(SETTINGS.map((k) => [k, opt[k] || '']));
cfg.browser = { ...(cfg.browser || {}), contextOptions: { ...(cfg.browser?.contextOptions || {}), ...contextOptions(settings, devices) } };

// Chrome draws date fields in its own language: start it in the project's.
const env = localeEnv(settings.locale);
if (env.LANG) {
  const lo = cfg.browser.launchOptions || {};
  cfg.browser.launchOptions = { ...lo, args: [...(lo.args || []), '--lang=' + settings.locale] };
}

mkdirSync(opt.out, { recursive: true });
writeFileSync(join(opt.out, 'env.sh'), Object.keys(env).length
  ? 'export ' + Object.entries(env).map(([k, v]) => `${k}='${v}'`).join(' ') + '\n' : '');
const type = visionType(settings.vision);
if (type) {
  // Playwright MCP requires each init page and calls its default export
  // with every tab it opens.
  const init = join(opt.out, 'bp-vision.cjs');
  writeFileSync(init, `exports.default = async ({ page }) => {
  const s = await page.context().newCDPSession(page);
  await s.send('Emulation.setEmulatedVisionDeficiency', { type: ${JSON.stringify(type)} });
};
`);
  cfg.browser.initPage = [...(cfg.browser.initPage || []), init];
}
delete cfg.secrets;
if (opt.secrets) {
  let s = {};
  try { s = JSON.parse(readFileSync(opt.secrets, 'utf8')); } catch (e) { console.error('bp-pw-setup: unreadable secrets file:', e.message); process.exit(1); }
  const keep = Object.entries(s || {}).filter(([k, v]) => /^[A-Z][A-Z0-9_]*$/.test(k) && typeof v === 'string' && v !== '');
  if (keep.length) cfg.secrets = Object.fromEntries(keep);
  const auth = siteCredentials(s);
  if (auth) cfg.browser.contextOptions.httpCredentials = auth;
}
const cfgFile = join(opt.out, 'pw-config.json');
writeFileSync(cfgFile, JSON.stringify(cfg), { mode: 0o600 });
chmodSync(cfgFile, 0o600);
writeFileSync(join(opt.out, 'settings.json'), JSON.stringify(settings));
