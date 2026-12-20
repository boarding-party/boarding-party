// Tests that the project editor's draft keeps what it doesn't edit: `node --test 'internal/board/uitest/*.test.mjs'`.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { fromProject, toJSON } from '../ui/project.js';

test('a save keeps the logins and each persona\'s login', () => {
  const p = {
    name: 'p', sites: ['https://x.test'],
    logins: [{ kind: 'admin', username: 'ann@x.test', password: 'pw' }],
    roles: [{ name: 'owner', personas: [{ name: 'Tom', traits: [], identity: {}, login: 'admin' }, { name: 'Ann', traits: [], identity: {} }], stories: [] }],
  };
  const out = toJSON(fromProject(p));
  assert.deepEqual(out.logins, p.logins);
  assert.equal(out.roles[0].personas[0].login, 'admin');
  assert.equal('login' in out.roles[0].personas[1], false);
});

test('a project without logins saves without the key', () => {
  const out = toJSON(fromProject({ name: 'p', sites: ['https://x.test'], roles: [] }));
  assert.equal('logins' in out, false);
});

test('a save keeps the site password, and drops it once cleared', () => {
  const siteAuth = { site: 'https://x.test', username: 'gate', password: ' pw ' };
  const d = fromProject({ name: 'p', sites: ['https://x.test'], siteAuth, roles: [] });
  assert.deepEqual(toJSON(d).siteAuth, siteAuth);
  d.siteAuth.username = ' '; d.siteAuth.password = '';
  assert.equal('siteAuth' in toJSON(d), false);
  assert.equal('siteAuth' in toJSON(fromProject({ name: 'p', sites: ['https://x.test'], roles: [] })), false);
});

test('the site password belongs to its site row and follows it', () => {
  const d = fromProject({ name: 'p', sites: ['https://www.x.test', 'https://App.x.test/login'], siteAuth: { site: 'https://app.x.test', username: 'gate', password: 'pw' }, roles: [] });
  assert.equal(d.siteAuth.row, d.sites[1].id, 'matched by origin');
  d.sites[1].v = 'https://app2.x.test';
  assert.equal(toJSON(d).siteAuth.site, 'https://app2.x.test');
  d.siteAuth.row = d.sites[0].id;
  assert.equal(toJSON(d).siteAuth.site, 'https://www.x.test');
});

test('a save keeps the APIs, and drops rows left empty', () => {
  const p = {
    name: 'p', sites: ['https://x.test'],
    apis: [{ name: 'market', url: 'https://api.market.example/v2', header: 'X-Key', key: 'Bearer abc' }, { name: 'open', url: 'https://open.example' }],
    roles: [],
  };
  const d = fromProject(p);
  assert.equal(d.apis.length, 2);
  d.apis.push({ id: 'x', name: ' ', url: '', header: '', key: '' });
  d.apis[1].name = ' open ';
  assert.deepEqual(toJSON(d).apis, [
    { name: 'market', url: 'https://api.market.example/v2', header: 'X-Key', key: 'Bearer abc' },
    { name: 'open', url: 'https://open.example' },
  ]);
  assert.equal('apis' in toJSON(fromProject({ name: 'p', sites: ['https://x.test'], roles: [] })), false);
});

test("the built-in lead's limits survive a save", () => {
  const lead = { dailyBudget: 5, dailyRuns: 20, maxChildren: 9 };
  const out = toJSON(fromProject({ name: 'p', sites: ['https://x.test'], lead, roles: [] }));
  assert.deepEqual(out.lead, lead);
  assert.equal('lead' in toJSON(fromProject({ name: 'p', sites: ['https://x.test'], roles: [] })), false);
});
