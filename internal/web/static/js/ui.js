// @ts-check
// Generic, accessible UI pieces: tabs, menus, choice groups, modal dialogs,
// split views, and request-failure reporting. Feature modules use these;
// nothing here knows about OpenFGA.
import { $, $$, load, session, stateKey, store } from './core.js';

// ---- tabs: <fga-tabs> (WAI-ARIA tabs pattern: roving tabindex, arrows, Home/End) ----
//
// The element is the tablist. The server renders it with role="tablist" and
// its [role=tab] buttons; each tab names its panel with aria-controls (the
// panel may be anywhere on the page) and may have:
//   data-tab  a name to select it by (otherwise its id)
//   data-src  a URL that fills the panel the first time it is shown
// The markup's aria-selected="true" tab is selected first. On the tablist,
// data-remember="key" keeps the choice for this browser tab and store
// (data-remember-in="local": for this browser), and reselects it next time.
//
// The selected tab is marked by aria-selected only (CSS styles that), never a
// class: when htmx settles a swap it puts back the server's class attributes.
//
// Pages select tabs with select(), and hear about every selection from the
// "fgax:tab" event (detail: { name, panel }), sent from the tablist.

export class FgaTabs extends HTMLElement {
  connectedCallback() {
    if (!this.wired) {
      this.wired = true;
      this.addEventListener('click', (e) => {
        const tab = e.target instanceof Element ? e.target.closest('[role="tab"]') : null;
        if (tab && this.contains(tab)) this.select(tab);
      });
      this.addEventListener('keydown', (e) => this.onKey(e));
    }
    const saved = this.recall();
    this.select((saved && this.tab(saved)) || $('[role="tab"][aria-selected="true"]', this) || this.tabs[0]);
  }

  /** @returns {HTMLElement[]} */
  get tabs() { return $$('[role="tab"]', this); }
  /** @returns {string} the selected tab's name */
  get selected() {
    const t = $('[role="tab"][aria-selected="true"]', this);
    return t ? this.nameOf(t) : '';
  }
  /** @param {Element} tab */
  nameOf(tab) { return /** @type {HTMLElement} */ (tab).dataset.tab || tab.id; }
  /** @param {string} name @returns {HTMLElement | undefined} */
  tab(name) { return this.tabs.find((t) => this.nameOf(t) === name); }
  /** @param {Element} tab @returns {HTMLElement | null} */
  panelOf(tab) { return document.getElementById(tab.getAttribute('aria-controls') || ''); }

  /**
   * Selects a tab (by name, the tab, or its panel) and shows its panel,
   * loading the panel first if it has never been shown.
   * @param {string | Element | undefined | null} which
   * @returns {Promise<void>} when the panel is ready
   */
  select(which) {
    const tab = typeof which === 'string' ? this.tab(which)
      : this.tabs.find((t) => t === which || this.panelOf(t) === which);
    if (!tab) return Promise.resolve();
    for (const t of this.tabs) {
      const on = t === tab;
      t.setAttribute('aria-selected', String(on));
      t.tabIndex = on ? 0 : -1;
      const p = this.panelOf(t);
      if (p) p.hidden = !on;
    }
    const name = this.nameOf(tab);
    this.remember(name);
    const panel = this.panelOf(tab);
    this.dispatchEvent(new CustomEvent('fgax:tab', { bubbles: true, detail: { name, panel } }));
    if (tab.dataset.src && panel && !panel.dataset.loaded) {
      panel.dataset.loaded = '1';
      return load(tab.dataset.src, panel);
    }
    return Promise.resolve();
  }

  /** Arrow keys, Home and End move between tabs, selecting the one they reach. @param {KeyboardEvent} e */
  onKey(e) {
    const tabs = this.tabs;
    const i = tabs.indexOf(/** @type {HTMLElement} */ (e.target));
    if (i < 0) return;
    const next = { ArrowRight: i + 1, ArrowLeft: i - 1, Home: 0, End: tabs.length - 1 }[e.key];
    if (next === undefined) return;
    e.preventDefault();
    const t = tabs[(next + tabs.length) % tabs.length];
    t.focus();
    this.select(t);
  }

  get storage() { return this.dataset.rememberIn === 'local' ? store : session; }
  get key() { const k = this.dataset.remember || ''; return this.dataset.rememberIn === 'local' ? k : stateKey(k); }
  /** @returns {string | null} */
  recall() { return this.dataset.remember ? this.storage.get(this.key, null) : null; }
  /** @param {string} name */
  remember(name) { if (this.dataset.remember) this.storage.set(this.key, name); }
}

/** Defines <fga-tabs>, which sets up the tablists already on the page and every one added later. */
export function initTabs() {
  if (!customElements.get('fga-tabs')) customElements.define('fga-tabs', FgaTabs);
}

/**
 * The tablist holding an element (a tab), or matching a selector.
 * @param {string | Element | null} which
 * @returns {FgaTabs | null}
 */
export const tabsOf = (which) => /** @type {FgaTabs | null} */ (
  (typeof which === 'string' ? $(which) : which)?.closest('fga-tabs') ?? null);

// ---- menus: <fga-menu> (a dropdown that closes like a menu) ----
//
// Parts: one <details> child. Its <summary> is the button (style it with
// .btn); the element after it is the panel, which opens under the button,
// aligned right. A control in the panel marked data-autofocus takes focus
// when it opens.
// The menu closes on Escape (focus returns to the button if it was in the
// menu) and on a click outside it. Methods: close().
export class FgaMenu extends HTMLElement {
  constructor() {
    super();
    /** @param {MouseEvent} e */
    this.onClick = (e) => { if (!(e.target instanceof Node && this.contains(e.target))) this.close(); };
    /** @param {KeyboardEvent} e */
    this.onKeydown = (e) => {
      if (e.key !== 'Escape' || !this.details?.open) return;
      const inside = this.contains(document.activeElement);
      this.close();
      if (inside) /** @type {HTMLElement | null} */ (this.details.querySelector('summary'))?.focus();
    };
    this.onToggle = () => {
      if (this.details?.open) /** @type {HTMLElement | null} */ (this.details.querySelector('[data-autofocus]'))?.focus();
    };
  }

  /** @returns {HTMLDetailsElement | null} */
  get details() { return this.querySelector(':scope > details'); }

  connectedCallback() {
    document.addEventListener('click', this.onClick);
    document.addEventListener('keydown', this.onKeydown);
    this.addEventListener('toggle', this.onToggle, true); // toggle does not bubble
  }

  disconnectedCallback() {
    document.removeEventListener('click', this.onClick);
    document.removeEventListener('keydown', this.onKeydown);
    this.removeEventListener('toggle', this.onToggle, true);
  }

  close() { if (this.details?.open) this.details.open = false; }
}

/** Defines <fga-menu>. */
export function initMenus() {
  if (!customElements.get('fga-menu')) customElements.define('fga-menu', FgaMenu);
}

// ---- modal dialog: focus moves in, stays in, and returns on close ----

const FOCUSABLE = 'a[href], button:not([disabled]), input:not([disabled]):not([type="hidden"]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])';

export class ModalDialog {
  /** @param {HTMLElement} el the overlay; its [role=dialog] child holds the content */
  constructor(el) {
    this.el = el;
    /** @type {Element | null} */
    this.returnTo = null;
    el.addEventListener('keydown', (e) => {
      if (e.key === 'Escape') { e.stopPropagation(); this.close(); return; }
      if (e.key !== 'Tab') return;
      const f = $$(FOCUSABLE, el).filter((x) => x.offsetParent !== null);
      if (!f.length) return;
      const first = f[0], last = f[f.length - 1];
      if (e.shiftKey && document.activeElement === first) { e.preventDefault(); last.focus(); }
      else if (!e.shiftKey && document.activeElement === last) { e.preventDefault(); first.focus(); }
    });
    // A click on the backdrop (outside the dialog) closes it.
    el.addEventListener('click', (e) => { if (e.target === el) this.close(); });
  }
  get isOpen() { return !this.el.hidden; }
  open() {
    if (this.isOpen) return;
    this.returnTo = document.activeElement;
    this.el.hidden = false;
    ($('[autofocus]', this.el) || $(FOCUSABLE, this.el))?.focus();
  }
  close() {
    if (!this.isOpen) return;
    this.el.hidden = true;
    if (this.returnTo instanceof HTMLElement && this.returnTo.isConnected) this.returnTo.focus();
    this.returnTo = null;
  }
}

// ---- single-choice button groups: <fga-choice> ----
//
// The element is the group (role="group" with a label; styled .seg). Parts:
// its <button value="…"> children, the chosen one aria-pressed="true" (as
// the server renders it). Choosing another button presses it and sends
// fgax:choose (detail: { value }); choosing the pressed one does nothing.
// ←/→, Home and End move between the buttons without choosing (and are not
// page shortcuts there).
// Property: value, the chosen button's value; setting it presses that
// button and sends nothing.
export class FgaChoice extends HTMLElement {
  constructor() {
    super();
    this.wired = false;
  }

  connectedCallback() {
    if (this.wired) return;
    this.wired = true;
    this.addEventListener('click', (e) => {
      const b = e.target instanceof Element ? e.target.closest('button[value]') : null;
      if (!(b instanceof HTMLButtonElement) || !this.buttons.includes(b) || b.getAttribute('aria-pressed') === 'true') return;
      this.value = b.value;
      this.dispatchEvent(new CustomEvent('fgax:choose', { bubbles: true, detail: { value: b.value } }));
    });
    this.addEventListener('keydown', (e) => {
      const bs = this.buttons;
      const i = bs.indexOf(/** @type {HTMLButtonElement} */ (document.activeElement));
      const to = { ArrowLeft: i - 1, ArrowRight: i + 1, Home: 0, End: bs.length - 1 }[e.key];
      if (i < 0 || to === undefined) return;
      e.preventDefault();
      e.stopPropagation();
      bs[(to + bs.length) % bs.length]?.focus();
    });
  }

  /** @returns {HTMLButtonElement[]} */
  get buttons() { return /** @type {HTMLButtonElement[]} */ ([...this.querySelectorAll(':scope > button[value]')]); }

  get value() { return this.buttons.find((b) => b.getAttribute('aria-pressed') === 'true')?.value || ''; }

  set value(v) { for (const b of this.buttons) b.setAttribute('aria-pressed', String(b.value === v)); }
}

/** Defines <fga-choice>. */
export function initChoices() {
  if (!customElements.get('fga-choice')) customElements.define('fga-choice', FgaChoice);
}

// ---- split views: <fga-split> (a resizable pane beside the main view) ----
//
// The element is the layout (CSS grid). Parts, inside it:
//   [role=separator]           the drag handle; arrow keys resize it too
//   [data-act="toggle-pane"]   buttons that collapse or reopen the pane
//                              (aria-expanded is kept in step), such as a
//                              rail shown while it is collapsed
// Attributes:
//   data-pane="start|end"  which side the pane is on
//   data-key               remembers <key>Width and <key>Collapsed (store)
//   data-min               the narrowest pane, in px (at most 70% of the view)
//   data-size-on           a selector for the ancestor that holds --pane-w
//                          (one a re-render keeps), otherwise the element
//   collapsed              set while the pane is collapsed (CSS hides it)
// Methods: toggle(collapse?) returns whether it is now collapsed.
// Events: fgax:pane-resize after the pane's width changes (detail.toggled:
// it was collapsed or reopened), so the page can resize what it draws.
export class FgaSplit extends HTMLElement {
  constructor() {
    super();
    this.wired = false;
  }

  connectedCallback() {
    if (this.wired) return;
    this.wired = true;
    const w = store.get(`${this.dataset.key}Width`, null);
    if (w) this.setWidth(w);
    this.toggle(store.get(`${this.dataset.key}Collapsed`, false));
    this.addEventListener('click', (e) => {
      if (e.target instanceof Element && e.target.closest('[data-act="toggle-pane"]')?.closest('fga-split') === this) this.toggle();
    });
    const handle = this.handle;
    if (!handle) return;
    let dragging = false;
    handle.addEventListener('pointerdown', (e) => { dragging = true; handle.setPointerCapture(e.pointerId); });
    handle.addEventListener('pointermove', (e) => {
      if (!dragging) return;
      const r = this.getBoundingClientRect();
      this.setWidth(this.dataset.pane === 'end' ? r.right - e.clientX : e.clientX - r.left);
    });
    handle.addEventListener('pointerup', () => { dragging = false; this.resized(false); });
    handle.addEventListener('keydown', (e) => {
      if (e.key !== 'ArrowLeft' && e.key !== 'ArrowRight') return;
      e.preventDefault();
      const grow = (e.key === 'ArrowRight') === (this.dataset.pane !== 'end');
      this.setWidth(this.width + (grow ? 24 : -24));
      this.resized(false);
    });
  }

  /** @returns {HTMLElement | null} */
  get handle() { return this.querySelector(':scope > [role="separator"]'); }

  /** @returns {HTMLElement} */
  get holder() { return /** @type {HTMLElement} */ ((this.dataset.sizeOn && this.closest(this.dataset.sizeOn)) || this); }

  /** The pane's width in px, as laid out: from the element's edge to the separator. */
  get width() {
    const r = this.getBoundingClientRect();
    const h = this.handle?.getBoundingClientRect();
    if (!h) return 0;
    return this.dataset.pane === 'end' ? r.right - h.right : h.left - r.left;
  }

  /** Sets the pane's width (clamped) and remembers it. @param {number} px */
  setWidth(px) {
    const max = (this.getBoundingClientRect().width || window.innerWidth) * 0.7;
    const w = Math.round(Math.max(Number(this.dataset.min) || 0, Math.min(px, max)));
    this.holder.style.setProperty('--pane-w', `${w}px`);
    this.handle?.setAttribute('aria-valuenow', String(w));
    store.set(`${this.dataset.key}Width`, w);
  }

  /** @param {boolean} [collapse] collapse (true) or reopen (false); toggles when omitted */
  toggle(collapse) {
    const was = this.hasAttribute('collapsed');
    const now = collapse ?? !was;
    this.toggleAttribute('collapsed', now);
    for (const b of this.querySelectorAll('[data-act="toggle-pane"]')) b.setAttribute('aria-expanded', String(!now));
    store.set(`${this.dataset.key}Collapsed`, now);
    if (now !== was) this.resized(true);
    return now;
  }

  /** @param {boolean} toggled */
  resized(toggled) { this.dispatchEvent(new CustomEvent('fgax:pane-resize', { bubbles: true, detail: { toggled } })); }
}

/** Defines <fga-split>. */
export function initSplits() {
  if (!customElements.get('fga-split')) customElements.define('fga-split', FgaSplit);
}


// ---- request failures ----

/**
 * Shows a dismissible message in the page-level alert region.
 * @param {string} text
 */
function notify(text) {
  const box = $('#page-alert');
  if (!box) return;
  const t = $('.pa-text', box);
  if (t) t.textContent = text;
  box.hidden = false;
}

/** Server errors replace the target's content; network failures are announced. */
export function initRequestErrors() {
  document.addEventListener('htmx:responseError', (/** @type {any} */ e) => {
    const t = e.detail.target;
    const body = e.detail.xhr?.responseText;
    // Containers show the server's error page fragment in place; form
    // controls (e.g. the relation <select>) can't, so announce instead.
    if (t && body && !t.matches('select, input, textarea')) t.innerHTML = body;
    else notify(`The server could not complete the request (HTTP ${e.detail.xhr?.status ?? '?'}).`);
  });
  const unreachable = () => notify('Could not reach the explorer server. Check the connection (or SSH tunnel) and try again.');
  document.addEventListener('htmx:sendError', unreachable);
  document.addEventListener('htmx:timeout', unreachable);
  document.addEventListener('click', (e) => {
    if (e.target instanceof Element && e.target.closest('#page-alert [data-act="dismiss"]')) {
      /** @type {HTMLElement} */ ($('#page-alert')).hidden = true;
    }
  });
}

// ---- <fga-more-list>: a list with "show N more" ----
//
// Parts: a <ul> whose rows past the first few are li.lu-extra (hidden), and
// the "show N more" button after it (data-more holds its text). The button
// reveals the rest in the same list, so it scrolls as one ([open] on the
// element; app.css), and toggles back to the first few.
export class FgaMoreList extends HTMLElement {
  constructor() {
    super();
    this.wired = false;
  }

  connectedCallback() {
    if (this.wired) return;
    this.wired = true;
    this.addEventListener('click', (e) => {
      const btn = e.target instanceof Element ? e.target.closest('[data-act="lu-more"]') : null;
      if (btn instanceof HTMLElement && this.contains(btn)) this.toggle(btn);
    });
  }

  /** @param {HTMLElement} btn */
  toggle(btn) {
    const list = /** @type {HTMLElement | null} */ (this.querySelector(':scope > ul'));
    if (!list) return;
    const open = !this.hasAttribute('open');
    this.toggleAttribute('open', open);
    for (const li of $$('.lu-extra', list)) /** @type {HTMLElement} */ (li).hidden = !open;
    btn.setAttribute('aria-expanded', String(open));
    btn.textContent = open ? 'show fewer' : btn.dataset.more || 'show more';
    if (!open) list.scrollTop = 0;
  }
}

/** Defines <fga-more-list>. */
export function initMoreLists() {
  if (!customElements.get('fga-more-list')) customElements.define('fga-more-list', FgaMoreList);
}
