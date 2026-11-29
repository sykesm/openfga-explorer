// @ts-check
// The Check form: per-tab persistence, collapse to a summary after a run,
// live walk progress and cancel, re-running with other options, and stepping
// through "who else has this?" users.
import { $, $$, base, load, rememberObject, session, stateKey, store } from './core.js';
import { picker, pickersIn } from './pickers.js';
import { onKey } from './shortcuts.js';
import { tabsOf } from './ui.js';

const form = () => /** @type {HTMLFormElement | null} */ ($('#check-form'));
/** @param {HTMLFormElement} f */
const formFields = (f) => /** @type {any[]} */ (Array.from(f.elements)).filter((el) => el.name && el.name !== 'field' && el.name !== 'mode');

// Set while re-running a restored check, so the result shows without a replay.
let restoring = false;
// The "who else has this?" user type to re-list after tracing one of its users.
/** @type {string | null} */
let relist = null;
/** @type {EventSource | null} */
let progress = null;

/** The form's fields as saved. @param {HTMLFormElement} f @returns {Record<string, unknown>} */
function currentFields(f) {
  /** @type {Record<string, unknown>} */
  const fields = {};
  for (const el of formFields(f)) fields[el.name] = el.type === 'checkbox' ? el.checked : el.value;
  return fields;
}

/** @param {{ ran?: boolean }} [opts] */
function saveCheck({ ran } = {}) {
  const f = form();
  if (!f) return;
  const prev = session.get(stateKey('check')) || {};
  const fields = currentFields(f);
  // Editing the form after a run means the shown result no longer matches it.
  session.set(stateKey('check'), { fields, ran: ran ?? (prev.ran && JSON.stringify(prev.fields) === JSON.stringify(fields)) });
}

/**
 * Reloads the relation options for the current user and object types, so
 * relations the user type can never reach are disabled.
 * @param {string} [relation] the relation to select (default: the current one)
 */
function refreshRelations(relation) {
  const sel = /** @type {HTMLSelectElement | null} */ ($('#relation-select'));
  if (!sel) return Promise.resolve();
  const q = new URLSearchParams({
    object_type: /** @type {HTMLSelectElement | null} */ ($('select[name="object_type"]'))?.value || '',
    user_type: /** @type {HTMLSelectElement | null} */ ($('select[name="user_type"]'))?.value || '',
    relation: relation ?? sel.value,
  });
  return load(`${base()}/relations?${q}`, sel);
}

function restoreCheck() {
  const f = form();
  if (!f) return;
  const p = new URLSearchParams(location.search);
  const saved = session.get(stateKey('check'));
  if (p.get('user') || p.get('object') || p.get('relation')) {
    // An explicit link wins. When it is the check last run in this tab (back
    // from Explore, say, with the page reloaded rather than kept by the
    // browser), the result it runs is a return: put back the view as it was.
    if (saved?.ran && JSON.stringify(currentFields(f)) === JSON.stringify(saved.fields)) restoring = true;
    return;
  }
  if (!saved?.fields) return;
  for (const el of formFields(f)) {
    if (!(el.name in saved.fields)) continue;
    if (el.type === 'checkbox') el.checked = !!saved.fields[el.name];
    else if (el.name !== 'relation') el.value = saved.fields[el.name];
  }
  pickersIn(f).forEach((p) => p.hint());
  refreshRelations(saved.fields.relation || '').then(() => {
    if (saved.ran) { restoring = true; htmx.trigger(f, 'submit'); }
  });
}

/** Collapses the form to the server's one-line summary of the check. @param {boolean} on */
function collapseForm(on) {
  const f = form();
  if (!f) return;
  const summary = $('#check-result .verdict')?.dataset.summary;
  if (on && !summary) return;
  f.classList.toggle('collapsed', on);
  const box = $('.qsummary', f);
  if (box) box.hidden = !on;
  const text = $('.qsummary .qs-text', f);
  if (summary && text) text.textContent = summary;
}

/**
 * Re-opens the form for editing. Focus goes to the form itself, not the User
 * box: focusing a picker opens its instance list over the form ("/" does
 * that on purpose). Tab moves into the fields.
 */
function editCheck() {
  collapseForm(false);
  form()?.focus();
}

/**
 * Shows (or hides) an option's help under the options; one at a time.
 * @param {HTMLElement} btn
 */
function toggleOptionHelp(btn) {
  const help = document.getElementById(btn.getAttribute('aria-controls') || '');
  if (!help) return;
  const open = help.hidden;
  for (const b of $$('[data-act="opt-help"]')) {
    const h = document.getElementById(b.getAttribute('aria-controls') || '');
    if (h) h.hidden = true;
    b.setAttribute('aria-expanded', 'false');
  }
  help.hidden = !open;
  btn.setAttribute('aria-expanded', String(open));
}

/** Sets the walk order on the form. @param {HTMLFormElement} f @param {string} order */
function setOrder(f, order) {
  const sel = /** @type {HTMLSelectElement | null} */ ($('select[name="order"]', f));
  if (sel) sel.value = order;
}

/** Re-runs the check with a field changed. @param {(f: HTMLFormElement) => void} change */
function rerun(change) {
  const f = form();
  if (!f) return;
  change(f);
  htmx.trigger(f, 'submit');
}

/** Re-traces the check for a listed user, then re-lists that user type. @param {HTMLElement} btn */
function traceUser(btn) {
  const f = form();
  if (!f) return;
  picker('#check-form', 'user')?.set(btn.dataset.user || '', btn.dataset.text || '');
  relist = /** @type {HTMLSelectElement | null} */ ($('#rpanel-others select[name="user_type"]'))?.value || null;
  saveCheck();
  htmx.trigger(f, 'submit');
  window.scrollTo({ top: 0 });
}

/** Re-lists the same user type in the "Who else?" tab after tracing one of its users. */
function reopenOthers() {
  if (relist === null) return;
  const list = $('#rpanel-others form.whohas');
  if (list) {
    tabsOf('#rtab-others')?.select('others');
    const sel = /** @type {HTMLSelectElement | null} */ ($('select[name="user_type"]', list));
    if (sel) sel.value = relist;
    htmx.trigger(list, 'submit');
  }
  relist = null;
}

/** Streams walk progress into the spinner while a check runs. @param {any} e htmx:configRequest */
function startProgress(e) {
  const id = Array.from(crypto.getRandomValues(new Uint8Array(12)), (b) => (b % 36).toString(36)).join('');
  e.detail.parameters.run_id = id;
  progress?.close();
  const text = $('#check-spinner .spin-text');
  progress = new EventSource(`${base()}/check/progress?id=${id}`);
  progress.addEventListener('progress', (m) => {
    const p = JSON.parse(m.data);
    if (text) text.textContent = `walking… ${p.calls} calls${p.current ? ` · ${p.current}` : ''}`;
  });
  progress.addEventListener('done', () => progress?.close());
}

function stopProgress() {
  progress?.close();
  progress = null;
  const text = $('#check-spinner .spin-text');
  if (text) text.textContent = 'walking…';
}

/**
 * Shows the "Why" steps in one reading: "up" (user to object) or "down"
 * (object to user). Remembered for this viewer.
 * @param {string} reading @param {boolean} [remember]
 */
function setReading(reading, remember = true) {
  const r = ['down', 'flat'].includes(reading) ? reading : 'up';
  for (const l of $$('.facts [data-reading]')) l.hidden = l.dataset.reading !== r;
  const choice = /** @type {import('./ui.js').FgaChoice | null} */ ($('fga-choice.reading-seg:defined'));
  if (choice) choice.value = r;
  if (remember) store.set('reading', r);
}

/** @param {MouseEvent} e */
function onClick(e) {
  const t = /** @type {Element} */ (e.target);
  const act = /** @type {HTMLElement | null} */ (t.closest('[data-act]'));
  const user = t.closest('.lu-trace');
  if (user instanceof HTMLElement && form()) { e.preventDefault(); traceUser(user); return; }
  if (!act || !form()) return;
  switch (act.dataset.act) {
    case 'cancel-check':
      htmx.trigger('#check-form', 'htmx:abort');
      stopProgress();
      $('#check-result')?.insertAdjacentHTML('afterbegin', '<div class="alert warn" role="status">Walk canceled.</div>');
      break;
    case 'all-paths': rerun((f) => setOrder(f, 'all')); break;
    case 'bigger':
      rerun((f) => {
        for (const [name, cap] of /** @type {[string, number][]} */ ([['max_calls', 5000], ['max_fanout', 1000], ['probe_limit', 1000]])) {
          const el = /** @type {HTMLInputElement | null} */ ($(`input[name="${name}"]`, f));
          if (el) el.value = String(Math.min(cap, (+el.value || +el.defaultValue) * 4));
        }
      });
      break;
    case 'opt-help': toggleOptionHelp(act); break;
    case 'edit-check': editCheck(); break;
    case 'reset-check': session.del(stateKey('check')); location.assign(`${base()}/check`); break;
    default:
  }
}

export function initCheckForm() {
  const f = form();
  if (!f) return;
  restoreCheck();
  f.addEventListener('input', () => saveCheck());
  f.addEventListener('change', () => saveCheck());
  document.addEventListener('click', onClick);
  // The Why reading, and the walk order (which re-runs the check).
  document.addEventListener('fgax:choose', (/** @type {any} */ e) => {
    if (e.target.matches('.reading-seg')) setReading(e.detail.value);
    else if (e.target.matches('.order-seg')) rerun((f) => setOrder(f, e.detail.value));
  });
  document.addEventListener('fgax:trace', resultShown);
  document.addEventListener('fgax:picked', (/** @type {any} */ e) => { if (e.detail.mode !== 'explore') saveCheck(); });
  // Relations the new user or object type can never have are disabled.
  f.addEventListener('fgax:type-changed', () => refreshRelations());
  document.addEventListener('htmx:configRequest', (/** @type {any} */ e) => { if (e.detail.elt?.id === 'check-form') startProgress(e); });
  document.addEventListener('htmx:afterRequest', (/** @type {any} */ e) => {
    if (e.detail.elt?.id !== 'check-form') return;
    stopProgress();
    if (e.detail.successful) collapseForm(true);
  });
  onKey('edit', editCheck);
  onKey('find', () => {
    if (f.classList.contains('collapsed')) collapseForm(false);
    picker('#check-form')?.open();
  });
}

/**
 * A result arrived (fga-trace, trace.js): remember that the form ran, say
 * whether this is a restored check (shown as kept, not replayed), and
 * re-list "who else" if a listed user was just traced.
 * @param {any} e fgax:trace
 */
function resultShown(e) {
  e.detail.restore = restoring;
  restoring = false;
  setReading(store.get('reading', 'up'), false);
  // An allowed check found both in tuples: remember them for the ID search.
  const v = /** @type {HTMLElement | null} */ ($('#check-result .verdict'));
  if (v?.classList.contains('v-allowed')) for (const o of [v.dataset.object, v.dataset.user]) rememberObject(o || '');
  saveCheck({ ran: true });
  reopenOthers();
}
