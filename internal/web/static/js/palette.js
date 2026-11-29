// @ts-check
// The command palette (Ctrl+K / ⌘K): pages, actions, and every type of the
// model (matched by name or relation, like the type finder). The type index
// is fetched once per page, on first open.
import { $, base } from './core.js';
import { Listbox } from './combobox.js';
import { rankTypes, relTag, typeWords } from './typematch.js';
import { ModalDialog } from './ui.js';

/** @typedef {{ label: string, hint: string, href?: string, act?: string }} Item */

/** @returns {Item[]} */
const pages = () => [
  { label: 'Explore', hint: 'types, instances, and their edges', href: `${base()}/explore` },
  { label: 'Check', hint: 'explain why a user has (or lacks) access', href: `${base()}/check` },
  { label: 'Scenarios', hint: 'tuples and expectations, in a sandbox', href: `${base()}/scenarios` },
  { label: 'Changes', hint: 'tuple writes and deletes over time', href: `${base()}/changes?range=1h` },
  { label: 'Model', hint: 'the model, its modules, and model checks', href: `${base()}/model` },
  { label: 'What changed in this version?', hint: 'compare with the previous model', href: `${base()}/model/diff` },
  { label: 'Keyboard shortcuts', hint: 'help', act: 'help' },
];

// ---- <fga-palette> ----
//
// The element is the modal overlay. Parts: a [role=dialog] holding the
// search box (.palette-q, role="combobox") and the results (#palette-list,
// role="listbox"). Ctrl+K / ⌘K opens and closes it, as does any
// [data-act="palette"] button. Choosing a result goes to its page, or
// presses the button it names (data-act).
// Methods: open(), close().
class FgaPalette extends HTMLElement {
  constructor() {
    super();
    /** @type {{ label: string, rels: string[], module: string }[] | null} the model's types */
    this.index = null;
    /** @type {Item[]} the results shown */
    this.items = [];
    this.wired = false;
  }

  connectedCallback() {
    if (this.wired || !document.body.dataset.base) return;
    this.wired = true;
    this.dialog = new ModalDialog(this);
    this.q = /** @type {HTMLInputElement} */ ($('.palette-q', this));
    this.list = new Listbox(this.q, /** @type {HTMLElement} */ ($('#palette-list', this)), (v) => this.go(Number(v)));
    this.q.addEventListener('input', () => this.render());
    this.q.addEventListener('keydown', (e) => this.list?.onKey(e));
    document.addEventListener('keydown', (e) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') { e.preventDefault(); if (this.dialog?.isOpen) this.close(); else this.open(); }
    });
    document.addEventListener('click', (e) => {
      if (e.target instanceof Element && e.target.closest('[data-act="palette"]')) this.open();
    });
  }

  async open() {
    if (!this.dialog || !this.q) return;
    this.q.value = '';
    this.dialog.open();
    this.render();
    await this.loadIndex();
    this.render();
  }

  close() { this.dialog?.close(); }

  async loadIndex() {
    if (this.index) return;
    try {
      const r = await fetch(`${base()}/api/types`);
      this.index = (await r.json()).map((/** @type {any} */ e) => ({ label: e.t, rels: e.r || [], module: e.m || '' }));
    } catch { this.index = []; }
  }

  /** Lists the pages and types that match what is typed. */
  render() {
    const q = this.q?.value || '';
    const words = typeWords(q);
    const pageItems = pages().filter((p) => words.every((w) => `${p.label} ${p.hint}`.toLowerCase().includes(w)));
    const types = rankTypes(this.index || [], q).slice(0, words.length ? 40 : 8).map(({ o, m }) => ({
      label: o.label,
      hint: m.rels.length ? relTag(m.rels) : `type${o.module ? ` · module ${o.module}` : ''}`,
      href: `${base()}/explore?type=${encodeURIComponent(o.label)}`,
    }));
    this.items = [...pageItems, ...types];
    this.list?.show(this.items.length
      ? this.items.map((it, i) => ({ value: String(i), label: it.label, hint: it.hint }))
      : [{ note: `Nothing matches “${q}”.` }]);
  }

  /** Goes to result i: its page, or the button it names. @param {number} i */
  go(i) {
    const it = this.items[i];
    if (!it) return;
    this.close();
    if (it.href) location.assign(it.href);
    else if (it.act) /** @type {HTMLElement | null} */ ($(`[data-act="${it.act}"]`))?.click();
  }
}

/** Defines <fga-palette>. */
export function initPalette() {
  if (!customElements.get('fga-palette')) customElements.define('fga-palette', FgaPalette);
}
