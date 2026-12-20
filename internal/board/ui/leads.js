// Lead page: a lead's spend, the personas it made, and its decisions.
//
// Children, reasons and decisions are agent-written and untrusted: render
// them only as text through htm/Preact.
import { useState } from './vendor/hooks.module.js';
import { html, api, confirmDialog, fmtWhen, runHref, usePoll } from './lib.js';
import { askLine, raiseLabel, keepLabel, logLine } from './ask-rules.js';
import { taskStatus, lastDay } from './lead-rules.js';

const POLL_MS = 15000;

export const leadHref = (name) => `#/leads/${encodeURIComponent(name)}`;

const money = (n) => '$' + (Number(n) || 0).toFixed(2);
const plural = (n, one, many) => `${n} ${n === 1 ? one : many}`;

export function LeadPage({ name, runs: allRuns, status, queue }) {
  const [data, setData] = useState(null);
  const [err, setErr] = useState('');
  const [missing, setMissing] = useState(false);
  const [note, setNote] = useState('');
  const [busy, setBusy] = useState(false);
  const [tick, setTick] = useState(0);

  usePoll(async (stale) => {
    try {
      const d = await api(`api/leads/${encodeURIComponent(name)}`);
      if (stale()) return null;
      setData(d); setErr('');
    } catch (e) {
      if (stale()) return null;
      if (e.status === 404) { setMissing(true); return null; }
      setErr(e.message);
    }
    return POLL_MS;
  }, [name, tick]);

  const runNow = async () => {
    setBusy(true); setNote('');
    try {
      await api(`api/leads/${encodeURIComponent(name)}/wake`, { method: 'POST' });
      setNote('Queued. The lead runs when nothing else is running.');
    } catch (e) {
      setNote(e.status === 409 ? 'The lead is already queued or running.' : e.message);
    } finally {
      setBusy(false);
    }
  };

  if (missing) {
    return html`<section class="page"><div class="empty"><b>${name} is not a lead</b>Tick a lead power on the persona in <a href="#/project/roles">Project</a>, then save.</div></section>`;
  }
  if (!data) {
    return html`<section class="page">${err ? html`<div class="note bad">Could not load the lead: ${err}</div>` : html`<p class="muted">Loading…</p>`}</section>`;
  }
  const { lead, usage, children = [], log = [], ask, builtin, tasks = [], maxSessions } = data;
  const l = lead.lead || {};
  const budget = l.dailyBudget != null ? l.dailyBudget : 5;
  const runs = l.dailyRuns || 10;
  const reload = () => setTick((t) => t + 1);
  return html`
    <section class="page wide">
      <div class="row between">
        <h1>${lead.name}</h1>
        ${builtin ? null : html`<button type="button" class="btn primary" disabled=${busy} onClick=${runNow}>Run now</button>`}
      </div>
      ${builtin
        ? html`<p class="lede">Your project's lead. Give it a task; it reads the stories you already have, adds only what is missing and runs it. Spent ${money(usage.spent)} of ${money(budget)} today, ${usage.runs} of ${runs} runs.</p>`
        : html`<p class="lede">Lead. Spent ${money(usage.spent)} of ${money(budget)} today, ${usage.runs} of ${runs} child runs.</p>`}
      ${note ? html`<div class="note" role="status">${note}</div>` : null}
      ${err ? html`<div class="note bad banner">Lost contact with the director: ${err}. Retrying.</div>` : null}
      ${!builtin && l.brief ? html`<p class="small">${l.brief}</p>` : null}
      ${ask && askLine(ask) ? html`<${AskCard} name=${lead.name} ask=${ask} onDone=${reload} />` : null}
      <div class="stack">
        ${builtin ? html`
          <${TaskForm} onAdded=${reload} />
          <${Tasks} tasks=${tasks} status=${status} max=${maxSessions} onChange=${reload} />
          <${Day} runs=${allRuns} queue=${queue} status=${status} />` : null}
        <div class="card">
          <h2>Personas it made</h2>
          ${children.length ? html`<ul class="children">${children.map((c) => html`<li key=${c.name}>
              <${Child} c=${c} lead=${lead.name} onChange=${reload} /></li>`)}</ul>`
            : html`<p class="muted small">${builtin ? 'None yet. The lead makes personas for the stories a task needs.' : 'None yet. The lead makes personas when it runs.'}</p>`}
        </div>
        <div class="card">
          <h2>Decisions</h2>
          ${log.length ? html`<ul class="decisions">${log.map((a) => html`<li key=${a.id}>
              <span class="muted">${a.runId ? html`<a href=${runHref(a.runId)}>${fmtWhen(a.created)}</a>` : fmtWhen(a.created)}</span>
              ${logLine(a).map((t) => html`<span>${t}</span>`)}
              <span class="why">${a.reason}</span></li>`)}</ul>`
            : html`<p class="muted small">No decisions yet.</p>`}
        </div>
      </div>
    </section>`;
}

const MAX_TASK = 1000;

// TaskForm is where the owner tells the lead what to look at.
function TaskForm({ onAdded }) {
  const [text, setText] = useState('');
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  const submit = async (e) => {
    e.preventDefault();
    if (!text.trim()) { setErr('Say what the lead should look at.'); return; }
    setBusy(true); setErr('');
    try {
      await api('api/lead/tasks', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ text }) });
      setText('');
      onAdded();
    } catch (e2) {
      setErr(e2.message);
    } finally {
      setBusy(false);
    }
  };
  return html`
    <form class="card taskform" onSubmit=${submit}>
      <h2><label for="lead-task">Give the lead a task</label></h2>
      <textarea id="lead-task" rows="3" maxlength=${MAX_TASK} value=${text} placeholder="Check the new Making Tax Digital checker"
        onInput=${(e) => setText(e.currentTarget.value)}></textarea>
      <p class="hint">Plain words are enough: a new page, a kind of user nobody plays yet, a flow that worries you. A task costs money: the lead's own runs and the runs of the stories it adds, inside today's budget.</p>
      ${err ? html`<div class="note bad" role="alert">${err}</div>` : null}
      <div class="row"><button type="submit" class="btn primary" disabled=${busy}>${busy ? 'Giving…' : 'Give task'}</button></div>
    </form>`;
}

// Tasks lists what the lead was asked, newest first. Text and summaries
// render as text only: the summary is agent-written.
function Tasks({ tasks, status, max, onChange }) {
  const [busy, setBusy] = useState(0);
  const [err, setErr] = useState('');
  const cancel = async (t) => {
    if (!(await confirmDialog('Cancel this task? A lead run already going finishes; nothing more starts for it.', { confirm: 'Cancel task', danger: true }))) return;
    setBusy(t.id); setErr('');
    try {
      await api(`api/lead/tasks/${t.id}`, { method: 'DELETE' });
    } catch (e) {
      if (e.status !== 404) setErr(e.message); // already finished: the list says so
    } finally {
      setBusy(0);
      onChange();
    }
  };
  return html`
    <div class="card">
      <h2>Tasks</h2>
      ${tasks.length ? html`<ul class="tasks">${tasks.map((t) => {
        const st = taskStatus(t, status, max);
        return html`<li key=${t.id}>
          <div class="head">
            <span class=${'tag ' + st.tone}>${st.label}</span>
            <span class="small muted" title=${t.by ? `Given by ${t.by}` : ''}>${fmtWhen(t.created)}</span>
            ${t.state === 'open' ? html`<button type="button" class="btn small ghost" disabled=${busy === t.id} onClick=${() => cancel(t)}>Cancel</button>` : null}
          </div>
          <p class="tasktext">${t.text}</p>
          ${t.summary ? html`<p class="tasksum">${t.summary}</p>` : null}
        </li>`;
      })}</ul>` : html`<p class="muted small">No tasks yet. The lead does nothing, and spends nothing, until you give it one.</p>`}
      ${err ? html`<div class="note bad" role="alert">Could not cancel the task: ${err}</div>` : null}
    </div>`;
}

// Day says what is coming up and what the last 24 hours came to.
function Day({ runs, queue, status }) {
  const d = lastDay(runs, Date.now());
  const q = queue || [];
  const due = (status && status.due) || [];
  const held = status && status.paused ? 'Runs are paused.' : status && status.overBudget ? "Today's budget is spent." : '';
  return html`
    <div class="card day">
      <h2>Coming up</h2>
      ${q.length || due.length ? html`<ul class="plain">
          ${q.slice(0, 5).map((x) => html`<li key=${x.id}><b>${x.persona}</b> · ${x.story === '(lead)' ? 'Lead run' : x.story} <span class="muted">${x.reason}</span></li>`)}
          ${q.length > 5 ? html`<li class="muted">and ${q.length - 5} more queued</li>` : null}
          ${due.slice(0, 5).map((x, i) => html`<li key=${'d' + i}><b>${x.persona}</b> <span class="muted">on a schedule${x.reason ? ': ' + x.reason : ''}</span></li>`)}
        </ul>`
        : html`<p class="muted small">Nothing is queued and no role has a schedule: runs start only when you start one or give the lead a task. A role's schedule is set in <a href="#/project/roles">Project → Roles</a>.</p>`}
      ${held ? html`<p class="hint">${held}</p>` : null}
      <h2 class="later">Last 24 hours</h2>
      ${d.runs ? html`<p class="small">${plural(d.runs, 'run', 'runs')} finished: ${d.passed} done, ${d.failed} failed or stuck, ${plural(d.bugs, 'bug', 'bugs')} reported, ${money(d.cost)} spent.${d.replays ? ` ${plural(d.replays, 'was a free replay', 'were free replays')}.` : ''} <a href="#/runs">See the runs</a></p>`
        : html`<p class="muted small">No run finished in the last 24 hours.</p>`}
    </div>`;
}

// AskCard is the lead's newest ask while its limit is below it, with a
// button that raises the limit. The reason is agent-written text.
function AskCard({ name, ask, onDone }) {
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');
  // answer posts the owner's raise or no; busy names the button pressed.
  const answer = async (path, body) => {
    setBusy(path); setErr('');
    try {
      await api(`api/leads/${encodeURIComponent(name)}/${path}`, {
        method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body),
      });
      onDone();
    } catch (e) { setErr(e.message); setBusy(false); }
  };
  return html`
    <div class="card askcard" role="status">
      <h2>${name} needs more room</h2>
      <p>${askLine(ask)} ${ask.reason ? html`<span class="why">“${ask.reason}”</span>` : null}</p>
      <div class="row">
        <button type="button" class="btn primary" disabled=${!!busy} onClick=${() => answer('raise', { limit: ask.limit, to: ask.to })}>${busy === 'raise' ? 'Saving…' : raiseLabel(ask)}</button>
        <button type="button" class="btn" disabled=${!!busy} onClick=${() => answer('decline', { limit: ask.limit })}>${busy === 'decline' ? 'Saving…' : keepLabel(ask)}</button>
        ${ask.runId ? html`<a class="small" href=${runHref(ask.runId)}>See the run</a>` : null}
      </div>
      <p class="hint">A raise counts from the lead's next run. If you keep it, the lead stops asking until you change this limit on the Project page.</p>
      ${err ? html`<div class="note bad" role="alert">${err}</div>` : null}
    </div>`;
}

function Child({ c, lead, onChange }) {
  const [editing, setEditing] = useState(false);
  const [traits, setTraits] = useState('');
  const [goals, setGoals] = useState([]);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');

  const open = () => {
    setTraits((c.persona.traits || []).join(', '));
    setGoals((c.stories || []).map((s) => s.goal));
    setErr(''); setEditing(true);
  };
  const adopt = async (e) => {
    e.preventDefault();
    setBusy(true); setErr('');
    const persona = { ...c.persona, traits: traits.split(',').map((t) => t.trim()).filter(Boolean) };
    const stories = (c.stories || []).map((s, i) => ({ ...s, goal: (goals[i] || '').trim() }));
    try {
      await api(`api/children/${encodeURIComponent(c.name)}`, {
        method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ persona, stories }) });
      onChange();
    } catch (e2) {
      setErr(e2.message);
    } finally {
      setBusy(false);
    }
  };
  const remove = async () => {
    if (!(await confirmDialog(`Delete ${c.name}? Its runs stay on the Runs page.`, { confirm: 'Delete persona', danger: true }))) return;
    setBusy(true); setErr('');
    try {
      await api(`api/children/${encodeURIComponent(c.name)}`, { method: 'DELETE' });
      onChange();
    } catch (e) {
      setErr(e.message);
      setBusy(false);
    }
  };

  return html`
    <div class="head">
      <b>${c.name}</b>
      ${c.stopped ? html`<span class="tag idle">Stopped</span>` : null}
      <span class="small muted">${plural(c.runs, 'run', 'runs')}, ${plural(c.bugs, 'bug', 'bugs')}</span>
    </div>
    <span class="small muted">Made by ${lead}: ${c.reason}</span>
    ${c.loginWait ? html`<a class="tag wait loginneed" href=${runHref(c.loginRun)}>Waiting for a login: ${c.loginWait}</a>` : null}
    <span class="small">${(c.stories || []).map((s) => s.name).join(', ')}</span>
    ${editing ? html`
      <form class="adopt" onSubmit=${adopt}>
        <label class="field"><span class="sublabel">Traits (comma separated)</span>
          <input value=${traits} onInput=${(e) => setTraits(e.currentTarget.value)} /></label>
        ${(c.stories || []).map((s, i) => html`<label key=${s.name} class="field"><span class="sublabel">${s.name}</span>
          <textarea rows="2" value=${goals[i] || ''} onInput=${(e) => { const v = e.currentTarget.value; setGoals((g) => g.map((x, j) => (j === i ? v : x))); }}></textarea></label>`)}
        <span class="hint">Adopting makes this persona yours. The lead stops changing it.</span>
        <div class="row"><button type="submit" class="btn primary" disabled=${busy}>Adopt</button>
          <button type="button" class="btn" onClick=${() => setEditing(false)}>Cancel</button></div>
      </form>`
      : html`<div class="row">
          <button type="button" class="btn small" disabled=${busy} onClick=${open}>Edit and adopt</button>
          <button type="button" class="btn small ghost" disabled=${busy} onClick=${remove}>Delete</button></div>`}
    ${err ? html`<div class="note bad" role="alert">${err}</div>` : null}`;
}
