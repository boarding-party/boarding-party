// Rules for the project's own lead: whether a project has one, how a task
// reads, and what the last day's runs came to.

// BUILTIN_LEAD is project.BuiltinLead: the lead the director adds.
export const BUILTIN_LEAD = 'Lead';

// hasBuiltinLead mirrors project.WithBuiltinLead: a set-up project has the
// lead unless a role or persona already has its name.
export function hasBuiltinLead(project) {
  const roles = (project && project.roles) || [];
  if (!roles.length) return false;
  const taken = (n) => String(n || '').toLowerCase() === BUILTIN_LEAD.toLowerCase();
  return !roles.some((r) => taken(r.name) || (r.personas || []).some((p) => taken(p.name)));
}

// taskStatus is a task's state as a label and a tag tone. status is the
// board's /api/status (paused, overBudget); max is the cap on sessions.
export function taskStatus(task, status, max) {
  const s = status || {};
  if (task.state === 'done') return { label: 'Done', tone: 'ok' };
  if (task.state === 'stopped') return { label: 'Stopped', tone: 'bad' };
  if (task.state === 'cancelled') return { label: 'Cancelled', tone: 'idle' };
  if (s.paused) return { label: 'Waiting: runs are paused', tone: 'hold' };
  if (s.overBudget) return { label: "Waiting: today's budget is spent", tone: 'hold' };
  if (!task.sessions) return { label: 'Waiting to start', tone: 'idle' };
  return { label: `Working · session ${task.sessions}${max ? ` of ${max}` : ''}`, tone: 'run' };
}

const DAY_MS = 24 * 60 * 60 * 1000;
const FAILED = new Set(['failed', 'stuck']);

// lastDay sums the runs started in the 24 hours before now (ms): how many
// finished (runs), passed and failed, the bugs they reported, how many were
// free replays or lead runs, and what they cost.
export function lastDay(runs, now) {
  const out = { runs: 0, passed: 0, failed: 0, bugs: 0, replays: 0, lead: 0, cost: 0 };
  for (const r of runs || []) {
    const at = Date.parse(r.started);
    if (!(at > now - DAY_MS) || at > now) continue;
    const failed = FAILED.has(r.state);
    if (r.state !== 'done' && !failed) continue;
    out.runs++;
    if (failed) out.failed++; else out.passed++;
    out.bugs += r.bugs || 0;
    if (r.kind === 'replay') out.replays++;
    if (r.story === '(lead)') out.lead++;
    out.cost += typeof r.cost === 'number' ? r.cost : 0;
  }
  out.cost = Math.round(out.cost * 100) / 100;
  return out;
}
