import test from 'node:test';
import assert from 'node:assert/strict';
import { BUILTIN_LEAD, hasBuiltinLead, taskStatus, lastDay } from '../ui/lead-rules.js';

const proj = (roles) => ({ name: 'p', roles });

test('a set-up project has the built-in lead unless the name is taken', () => {
  assert.equal(BUILTIN_LEAD, 'Lead');
  assert.equal(hasBuiltinLead(null), false);
  assert.equal(hasBuiltinLead(proj([])), false);
  assert.equal(hasBuiltinLead(proj([{ name: 'owner', personas: [{ name: 'Tom' }] }])), true);
  assert.equal(hasBuiltinLead(proj([{ name: 'lead', personas: [] }])), false);
  assert.equal(hasBuiltinLead(proj([{ name: 'owner', personas: [{ name: 'LEAD' }] }])), false);
});

test('a task reads as waiting, working, done, stopped or cancelled', () => {
  assert.deepEqual(taskStatus({ state: 'open', sessions: 0 }, {}), { label: 'Waiting to start', tone: 'idle' });
  assert.deepEqual(taskStatus({ state: 'open', sessions: 0 }, { paused: true }), { label: 'Waiting: runs are paused', tone: 'hold' });
  assert.deepEqual(taskStatus({ state: 'open', sessions: 0 }, { overBudget: true }), { label: "Waiting: today's budget is spent", tone: 'hold' });
  assert.deepEqual(taskStatus({ state: 'open', sessions: 2 }, {}, 6), { label: 'Working · session 2 of 6', tone: 'run' });
  assert.deepEqual(taskStatus({ state: 'open', sessions: 2 }, { overBudget: true }, 6), { label: "Waiting: today's budget is spent", tone: 'hold' });
  assert.deepEqual(taskStatus({ state: 'done', sessions: 3 }, {}), { label: 'Done', tone: 'ok' });
  assert.deepEqual(taskStatus({ state: 'stopped', sessions: 6 }, {}), { label: 'Stopped', tone: 'bad' });
  assert.deepEqual(taskStatus({ state: 'cancelled', sessions: 0 }, {}), { label: 'Cancelled', tone: 'idle' });
});

test('the last day counts finished runs, bugs and cost, and leaves lead runs out of the stories', () => {
  const now = Date.parse('2026-12-20T12:00:00Z');
  const runs = [
    { state: 'done', story: 'pay', started: '2026-12-20T10:00:00Z', bugs: 2, cost: 0.5 },
    { state: 'failed', story: 'pay', started: '2026-12-20T09:00:00Z', bugs: 0, cost: 0.25 },
    { state: 'stuck', story: 'pay', started: '2026-12-20T08:00:00Z' },
    { state: 'done', story: '(lead)', started: '2026-12-20T07:00:00Z', cost: 0.1 },
    { state: 'running', story: 'pay', started: '2026-12-20T11:59:00Z' },
    { state: 'done', story: 'pay', started: '2026-12-18T10:00:00Z', bugs: 5, cost: 9 },
    { state: 'done', kind: 'replay', story: 'pay', started: '2026-12-20T06:00:00Z' },
  ];
  assert.deepEqual(lastDay(runs, now), { runs: 5, passed: 3, failed: 2, bugs: 2, replays: 1, lead: 1, cost: 0.85 });
  assert.deepEqual(lastDay([], now), { runs: 0, passed: 0, failed: 0, bugs: 0, replays: 0, lead: 0, cost: 0 });
  assert.deepEqual(lastDay(null, now), { runs: 0, passed: 0, failed: 0, bugs: 0, replays: 0, lead: 0, cost: 0 });
});
