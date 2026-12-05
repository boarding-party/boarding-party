// Smoke (in the image): bp-browser starts Playwright MCP behind the tool gate
// with the persona's settings, loaded the way Playwright MCP loads them.
// A keyboard-only persona with reduced motion gets no click tool (nor a
// javascript: URL), types into the focused field, and the page sees reduced
// motion, in the project's language and time zone. A zoomed UK persona with no colour vision gets a 200% layout and grey
// screenshots. Both record video at the CSS viewport, not Playwright MCP's
// 800 px default, with the page filling the frame. A persona with a login
// types its password by name and the page gets the value, which never shows
// in what the tools return; it can screenshot the page into /workspace/files
// and attach that, but never the password file.
import http from 'node:http';
import { spawn, spawnSync } from 'node:child_process';
import { mkdtempSync, readFileSync, readdirSync } from 'node:fs';
import { createRequire } from 'node:module';
import { tmpdir } from 'node:os';
import { join } from 'node:path';

const fail = (m) => { console.error('FAIL ' + m); process.exit(1); };

const page = `<!doctype html><title>form</title>
<label>Name <input id="n"></label>
<p id="m"></p><p id="w"></p><p id="l"></p>
<div style="width:120px;height:120px;background:rgb(255,0,0)"></div>
<script>
document.getElementById('m').textContent = matchMedia('(prefers-reduced-motion: reduce)').matches ? 'motion reduced' : 'motion full';
document.getElementById('w').textContent = 'width ' + innerWidth;
document.getElementById('l').textContent = 'speaks ' + navigator.language + ' in ' + Intl.DateTimeFormat().resolvedOptions().timeZone + ', dates ' + new Date(Date.UTC(2026, 10, 3, 12)).toLocaleDateString();
</script>`;
const secret = 'S3cret pass!';
const login = `<!doctype html><title>sign in</title>
<label>Password <input id="p" type="password" oninput="document.getElementById('s').textContent = this.value === ${JSON.stringify(secret).replace(/"/g, "'")} ? 'password right' : 'password wrong'"></label>
<p id="s">password empty</p>
<label>Nickname <input id="nick"></label>
<label>Screenshot <input id="f" type="file" onchange="this.files[0].arrayBuffer().then((b) => { const u = new Uint8Array(b); document.getElementById('g').textContent = 'got ' + this.files[0].name + (u[1] === 0x50 && u[2] === 0x4e && u[3] === 0x47 ? ' png' : ' not png'); })"></label>
<p id="g">got nothing</p>`;
const srv = http.createServer((req, res) => {
  if (req.url === '/secrets/tk') { res.writeHead(200, { 'Content-Type': 'application/json' }); return res.end(JSON.stringify({ BP_LOGIN_PASSWORD: secret, httpCredentials: { username: 'gate', password: 'Gate pw', origin: url.slice(0, -1) } })); }
  if (req.url === '/gated') {
    if (req.headers.authorization !== 'Basic ' + Buffer.from('gate:Gate pw').toString('base64')) { res.writeHead(401, { 'WWW-Authenticate': 'Basic realm="staging"' }); return res.end('locked'); }
    res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' }); return res.end('<!doctype html><title>gated</title><p>inside the gate</p>');
  }
  if (req.url === '/secrets/gone') { res.writeHead(404); return res.end(); }
  res.writeHead(200, { 'Content-Type': 'text/html; charset=utf-8' }); res.end(req.url === '/login' ? login : page);
});
await new Promise((r) => srv.listen(0, '127.0.0.1', r));
const url = `http://127.0.0.1:${srv.address().port}/`;

// session starts bp-browser with settings and returns its MCP client.
async function session(settings, cwd) {
  const p = spawn(process.env.BP_BROWSER || '/opt/bp/bp-browser', [...settings,
    '--headless', '--isolated', '--no-sandbox', '--browser=chromium', '--caps=devtools,storage', '--output-dir=' + join(cwd, 'out')], { cwd, stdio: ['pipe', 'pipe', 'inherit'] });
  const replies = new Map();
  let buf = '';
  p.stdout.on('data', (d) => {
    buf += d;
    for (let i; (i = buf.indexOf('\n')) >= 0;) {
      const line = buf.slice(0, i); buf = buf.slice(i + 1);
      let m;
      try { m = JSON.parse(line); } catch { fail('non-protocol output on stdout: ' + line); }
      if (m.id !== undefined) replies.set(m.id, m);
    }
  });
  let id = 0;
  const ask = (method, params) => {
    const n = ++id;
    p.stdin.write(JSON.stringify({ jsonrpc: '2.0', id: n, method, params }) + '\n');
    return new Promise((resolve, reject) => {
      const t0 = Date.now();
      const tick = () => (replies.has(n) ? resolve(replies.get(n)) : Date.now() - t0 > 60000 ? reject(new Error(`no reply to ${method}`)) : setTimeout(tick, 20));
      tick();
    });
  };
  const call = async (name, args) => {
    const r = await ask('tools/call', { name, arguments: args });
    return { error: !!r.result?.isError, text: (r.result?.content || []).map((c) => c.text || '').join('\n') };
  };
  await ask('initialize', { protocolVersion: '2025-06-18', capabilities: {}, clientInfo: { name: 'smoke', version: '1' } });
  p.stdin.write(JSON.stringify({ jsonrpc: '2.0', method: 'notifications/initialized' }) + '\n');
  return { ask, call, kill: () => p.kill() };
}

// videoDims reads the size of the one recording under dir with Playwright's ffmpeg.
function videoDims(dir) {
  const webm = readdirSync(dir, { recursive: true }).find((f) => String(f).endsWith('.webm'));
  if (!webm) fail('no video under ' + dir);
  const ff = readdirSync('/ms-playwright').find((d) => d.startsWith('ffmpeg-'));
  if (!ff) fail('no ffmpeg in /ms-playwright');
  const bin = readdirSync(join('/ms-playwright', ff)).find((f) => f.startsWith('ffmpeg'));
  const r = spawnSync(join('/ms-playwright', ff, bin), ['-i', join(dir, String(webm))], { encoding: 'utf8' });
  const m = /Video:.*?, (\d+)x(\d+)/.exec(r.stderr || '');
  if (!m) fail('cannot read the video size: ' + (r.stderr || '').slice(0, 400));
  return m[1] + 'x' + m[2];
}

// fillsFrame fails if the bottom-right pixel of the one recording under dir,
// a second in, is the grey (128) the encoder pads a frame smaller than the
// video with. The first frame can be black, before the page paints. Chromium
// decodes it: Playwright's ffmpeg only encodes webm.
async function fillsFrame(dir) {
  const webm = readdirSync(dir, { recursive: true }).find((f) => String(f).endsWith('.webm'));
  const req = createRequire(process.env.BP_PW_ROOT || '/usr/lib/node_modules/@playwright/mcp/');
  const b = await req('playwright-core').chromium.launch(process.env.BP_CHROMIUM ? { executablePath: process.env.BP_CHROMIUM } : {});
  const px = await (await b.newPage()).evaluate(async (b64) => {
    const v = document.createElement('video'); v.muted = true; v.src = 'data:video/webm;base64,' + b64;
    await new Promise((ok, bad) => { v.onloadeddata = ok; v.onerror = () => bad(new Error('cannot decode the video')); });
    v.currentTime = 1; await new Promise((ok) => { v.onseeked = ok; });
    const c = document.createElement('canvas'); c.width = v.videoWidth; c.height = v.videoHeight;
    const g = c.getContext('2d'); g.drawImage(v, 0, 0);
    return [...g.getImageData(c.width - 1, c.height - 1, 1, 1).data].slice(0, 3);
  }, readFileSync(join(dir, String(webm))).toString('base64'));
  await b.close();
  if (px.every((c) => Math.abs(c - 128) < 8)) fail(`the video's corner is padding grey rgb(${px}): the frame does not fill the video`);
  console.log(`video corner rgb(${px})`);
}

// Keyboard only, reduced motion.
const kbDir = mkdtempSync(join(tmpdir(), 'bp-kb-'));
const kb = await session(['--bp-assistive=keyboard-only', '--bp-display=reduced-motion', '--bp-locale=en-US', '--bp-timezone=Asia/Tokyo'], kbDir);
const names = (await kb.ask('tools/list', {})).result.tools.map((t) => t.name);
for (const t of ['browser_click', 'browser_type', 'browser_resize', 'browser_evaluate']) if (names.includes(t)) fail(`${t} is listed for a keyboard-only persona`);
for (const t of ['browser_press_key', 'browser_type_focused', 'browser_snapshot']) if (!names.includes(t)) fail(`${t} is missing`);
const rec = await kb.call('browser_start_video', {});
if (rec.error) fail('could not start the video: ' + rec.text);
if ((await kb.call('browser_navigate', { url })).error) fail('could not open the page');
const click = await kb.call('browser_click', { element: 'Name', target: 'e1' });
if (!click.error || !/keyboard/.test(click.text)) fail('a click was not refused: ' + click.text);
const js = await kb.call('browser_navigate', { url: "javascript:document.getElementById('n').value='clicked'" });
if (!js.error || !/keyboard/.test(js.text)) fail('a javascript: URL was not refused: ' + js.text);
if ((await kb.call('browser_press_key', { key: 'Tab' })).error) fail('Tab failed');
const typed = await kb.call('browser_type_focused', { text: 'Zoë £5' });
if (typed.error) fail('typing failed: ' + typed.text);
let snap = await kb.call('browser_snapshot', {});
if (!snap.text.includes('Zoë £5')) fail('the typed text is not in the field: ' + snap.text.slice(0, 800));
if (!snap.text.includes('motion reduced')) fail('the page does not see reduced motion: ' + snap.text.slice(0, 800));
if (!snap.text.includes('speaks en-US in Asia/Tokyo, dates 11/3/2026')) fail('the page does not see the language and time zone: ' + snap.text.slice(0, 800));
if (!snap.text.includes('width 1280')) fail('the default desktop is not 1280 wide: ' + snap.text.slice(0, 800));
const settings = JSON.parse(readFileSync('/tmp/bp-pw/settings.json', 'utf8'));
if (settings.assistive !== 'keyboard-only' || settings.display !== 'reduced-motion' || settings.locale !== 'en-US' || settings.timezone !== 'Asia/Tokyo') fail('settings not recorded: ' + JSON.stringify(settings));
if ((await kb.call('browser_stop_video', {})).error) fail('could not stop the video');
kb.kill();
if (videoDims(kbDir) !== '1280x800') fail('desktop video is ' + videoDims(kbDir) + ', want 1280x800');
await fillsFrame(kbDir);

// Zoom, no colour vision: the eyesight init page and the context options as
// Playwright MCP loads them from the run's config.
const dir = mkdtempSync(join(tmpdir(), 'bp-eye-'));
const eye = await session(['--bp-assistive=zoom', '--bp-vision=achromatopsia', '--bp-locale=en-GB'], dir);
const erec = await eye.call('browser_start_video', {});
if (erec.error) fail('could not start the zoomed video: ' + erec.text);
if ((await eye.call('browser_navigate', { url })).error) fail('could not open the page with zoom');
snap = await eye.call('browser_snapshot', {});
if (!snap.text.includes('width 640')) fail('zoom did not halve the layout width: ' + snap.text.slice(0, 800));
const shot = await eye.call('browser_take_screenshot', { filename: 'eye.png' });
if (shot.error) fail('screenshot failed: ' + shot.text);
// Chrome draws a date field in its own language, not the page's: a UK
// persona must see day, month, year.
const parts = await eye.call('browser_run_code_unsafe', { code: `async (page) => {
  await page.setContent('<input type="date" value="2026-11-03">');
  const s = await page.context().newCDPSession(page);
  const { nodes } = await s.send('Accessibility.getFullAXTree');
  return 'date parts ' + nodes.filter((n) => n.role && n.role.value === 'spinbutton').map((n) => n.name && n.name.value).join(',');
}` });
if (!parts.text.includes('date parts Day,Month,Year')) fail('an en-GB date field is not day, month, year: ' + parts.text.slice(0, 400));
if ((await eye.call('browser_stop_video', {})).error) fail('could not stop the zoomed video');
eye.kill();
if (videoDims(dir) !== '640x400') fail('zoomed video is ' + videoDims(dir) + ', want 640x400');
await fillsFrame(dir);
const png = readFileSync(join(dir, 'eye.png'));
const require = createRequire(process.env.BP_PW_ROOT || '/usr/lib/node_modules/@playwright/mcp/');
const browser = await require('playwright-core').chromium.launch(process.env.BP_CHROMIUM ? { executablePath: process.env.BP_CHROMIUM } : {});
const pg = await browser.newPage();
const red = await pg.evaluate(async (b64) => {
  const img = new Image(); img.src = 'data:image/png;base64,' + b64; await img.decode();
  const c = document.createElement('canvas'); c.width = img.width; c.height = img.height;
  const g = c.getContext('2d'); g.drawImage(img, 0, 0);
  const d = g.getImageData(0, 0, img.width, img.height).data;
  let n = 0;
  for (let i = 0; i < d.length; i += 4) if (d[i] > 200 && d[i + 1] < 80 && d[i + 2] < 80) n++;
  return n;
}, png.toString('base64'));
await browser.close();
if (red > 0) fail(`${red} red pixels in a screenshot with no colour vision`);

// The login password and a screenshot attached in the site. The browser's
// working folder is the workspace, as in the image (WORKDIR /workspace).
const ws = process.env.BP_WORKSPACE || '/workspace';
const pw = await session([`--secrets-url=${url}secrets/tk`], ws);
if ((await pw.call('browser_navigate', { url: url + 'login' })).error) fail('could not open the sign-in page');
snap = await pw.call('browser_snapshot', {});
const ref = (label) => (new RegExp(label + '[^\\n]*\\[ref=(e\\d+)\\]').exec(snap.text) || [])[1];
if ((await pw.call('browser_start_tracing', {})).error) fail('could not start tracing');
const typedPw = await pw.call('browser_type', { element: 'Password', target: ref('textbox "Password"'), text: 'BP_LOGIN_PASSWORD' });
if (typedPw.error) fail('typing the password failed: ' + typedPw.text);
snap = await pw.call('browser_snapshot', {});
if (!snap.text.includes('password right')) fail('the page did not get the password: ' + snap.text.slice(0, 800));
if ((typedPw.text + snap.text).includes(secret)) fail('the password showed in a tool reply');
// Typed key by key, the trace would hold the password one character per
// action, which no scrub can find: a secret goes in as one fill.
// The real password goes only into a password field: a page that talks the
// persona into typing the word into a text field gets nothing.
const intoText = await pw.call('browser_type', { element: 'Nickname', target: ref('textbox "Nickname"'), text: 'BP_LOGIN_PASSWORD' });
if (!intoText.error) fail('the password was typed into a text field');
const nick = await pw.call('browser_run_code_unsafe', { code: "async (page) => 'nick=' + await page.locator('#nick').inputValue()" });
if (nick.text.includes(secret)) fail('the password reached a text field');
if ((await pw.call('browser_stop_tracing', {})).error) fail('could not stop tracing');
const traced = readdirSync(join(ws, 'out', 'traces')).filter((f) => f.endsWith('.trace')).map((f) => readFileSync(join(ws, 'out', 'traces', f), 'utf8')).join('');
if (!traced) fail('no trace written');
if (traced.includes('"method":"type"')) fail('the password was typed key by key into the trace');
const shotPw = await pw.call('browser_take_screenshot', { filename: ws + '/files/shot-1.png' });
if (shotPw.error) fail('could not save a screenshot to the files folder: ' + shotPw.text);
const choose = await pw.call('browser_click', { element: 'Screenshot', target: ref('button "Screenshot"') || ref('Screenshot') });
if (choose.error) fail('could not open the file chooser: ' + choose.text);
const leak = await pw.call('browser_file_upload', { paths: ['/tmp/bp-secrets.json'] });
if (!leak.error) fail('the password file could be attached');
const up = await pw.call('browser_file_upload', { paths: [ws + '/files/shot-1.png'] });
if (up.error) fail('could not attach the screenshot: ' + up.text);
snap = await pw.call('browser_snapshot', {});
if (!snap.text.includes('got shot-1.png png')) fail('the site did not get the screenshot: ' + snap.text.slice(0, 800));
// The site's basic auth: the browser answers it, and the AI never sees it.
const gatedNav = await pw.call('browser_navigate', { url: url + 'gated' });
snap = await pw.call('browser_snapshot', {});
if (!snap.text.includes('inside the gate')) fail('the browser did not answer the basic auth: ' + gatedNav.text.slice(0, 400) + snap.text.slice(0, 400));
if ((gatedNav.text + snap.text).includes('Gate pw')) fail('the site password showed in a tool reply');
pw.kill();
// No password, no browser: a persona with a login would sign in wrong.
const gone = spawnSync(process.env.BP_BROWSER || '/opt/bp/bp-browser', [`--secrets-url=${url}secrets/gone`, '--headless'], { cwd: ws, input: '', encoding: 'utf8', timeout: 60000 });
if (gone.status === 0 || !/login password/.test(gone.stderr)) fail('a failed password fetch still started the browser: ' + gone.status + ' ' + gone.stderr);

srv.close();
console.log('browser ok');
process.exit(0);
