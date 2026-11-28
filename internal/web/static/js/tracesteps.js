// @ts-check
// Linking the check's "Why" steps to its graph. Each step lists the graph
// nodes it covers (data-nodes, from the node it establishes down to the one
// it rests on). Pointing at a step (hover, or focus on its ◎ button) lights
// up those nodes and the edges between them; the button pins the
// highlight, selects the established node, and brings the path into view.
// Selecting a node in the graph marks the steps that cover it.
import { $, $$, reducedMotion, scrollBehavior } from './core.js';
import { READABLE_ZOOM, reveal, traceLayout } from './tracegraph.js';

/**
 * The drawn graph, as the steps need it: byEnds finds the edge between two
 * nodes ("from>to").
 * @typedef {{ cy: any, player: { byEnds: Map<string, any> } }} StepsView
 */

/**
 * What pinning a step does to the rest of the trace view (trace.js).
 * @typedef {{ showGraph(): void, takeOver(): void, showDetail(node: any): void }} StepsPage
 */

/** The nodes and edges a step covers. @param {StepsView} v @param {Element} li */
function stepElements({ cy, player }, li) {
  const ids = (/** @type {HTMLElement} */ (li).dataset.nodes || '').split(' ').filter(Boolean);
  let eles = cy.collection();
  ids.forEach((id, i) => {
    eles = eles.union(cy.getElementById(id));
    if (i > 0) eles = eles.union(player.byEnds.get(`${ids[i - 1]}>${id}`) || cy.collection());
  });
  return eles;
}

/**
 * Links the Why steps to the graph. Returns what a graph tap does to the
 * steps (the graph's one tap handler calls it, see onGraphTap), or nothing
 * when there are no steps.
 * @param {HTMLElement} root the trace (fga-trace)
 * @param {StepsView} v
 * @param {StepsPage} page
 * @returns {{ tapped(target: any): void } | undefined}
 */
export function linkSteps(root, v, page) {
  const { cy } = v;
  const facts = $('#rpanel-why', root);
  if (!facts) return;
  /** @type {Element | null} the pinned step */
  let pinned = null;
  /** @param {Element | null} li */
  const light = (li) => {
    $$('li.step.pointed', facts).forEach((l) => l.classList.remove('pointed'));
    li?.classList.add('pointed');
    cy.batch(() => {
      cy.elements('.step-on, .step-dim').removeClass('step-on step-dim');
      const on = li || pinned;
      if (!on) return;
      // The rest recedes, so the path stands out even with the whole graph in view.
      const eles = stepElements(v, on);
      eles.addClass('step-on');
      cy.elements().not(eles).not('.objtag').addClass('step-dim'); // the object chips name the path: never dimmed
    });
  };
  /** @param {Element | null} li */
  const pin = (li) => {
    $$('li.step.pinned', facts).forEach((l) => l.classList.remove('pinned'));
    // The button is a toggle: pressed while its step is pinned.
    for (const b of $$('.step-loc[aria-pressed="true"]', facts)) b.setAttribute('aria-pressed', 'false');
    pinned = li;
    if (!li) { light(null); return; }
    li.classList.add('pinned');
    $(':scope > .step-loc', li)?.setAttribute('aria-pressed', 'true');
    page.showGraph(); // on phones, show the path where it is
    const ids = (/** @type {HTMLElement} */ (li).dataset.nodes || '').split(' ');
    let laid = false;
    for (const id of ids) if (cy.getElementById(id).style('display') === 'none' && reveal(cy, id)) laid = true;
    if (laid) traceLayout(cy);
    light(li);
    const eles = stepElements(v, li);
    const top = cy.getElementById(ids[0]);
    page.takeOver();
    cy.elements().unselect();
    top.select();
    page.showDetail(top);
    // Frame the path in the part of the graph the details card leaves clear
    // (its left), in one move: the final zoom and pan are worked out first
    // (at most 1.3; never below a readable zoom, a long path then shown from
    // its top), so the view does not settle and then jump.
    const card = $('#node-detail', root);
    const clear = Math.max(0, (card?.offsetWidth || 0) + 16);
    const room = Math.max(160, cy.width() - clear);
    const pad = 40;
    const bb = eles.boundingBox();
    const fit = Math.min((room - 2 * pad) / Math.max(1, bb.w), (cy.height() - 2 * pad) / Math.max(1, bb.h));
    const zoom = Math.max(READABLE_ZOOM, Math.min(1.3, fit));
    const across = bb.w * zoom <= room - 2 * pad ? (bb.x1 + bb.x2) / 2 : top.position('x');
    const down = bb.h * zoom <= cy.height() - 2 * pad;
    const pan = { x: room / 2 - across * zoom, y: down ? cy.height() / 2 - ((bb.y1 + bb.y2) / 2) * zoom : pad - bb.y1 * zoom };
    cy.stop();
    cy.animate({ zoom, pan, duration: reducedMotion() ? 0 : 260, easing: 'ease-in-out-cubic' });
    const canvas = $('#trace-canvas', root);
    const r = canvas?.getBoundingClientRect();
    if (r && (r.bottom < 0 || r.top > innerHeight)) canvas?.scrollIntoView({ block: 'nearest', behavior: scrollBehavior() });
  };
  /** @param {Event} e */
  const stepOf = (e) => /** @type {Element} */ (e.target).closest?.('li.step[data-nodes]') || null;
  facts.addEventListener('mouseover', (e) => light(stepOf(e)));
  facts.addEventListener('mouseleave', () => light(null));
  facts.addEventListener('focusin', (e) => { if (/** @type {Element} */ (e.target).matches('.step-loc')) light(stepOf(e)); });
  facts.addEventListener('focusout', () => light(null));
  facts.addEventListener('click', (e) => {
    if (!/** @type {Element} */ (e.target).closest('.step-loc')) return;
    const li = stepOf(e);
    pin(li === pinned ? null : li);
  });
  return {
    // Selecting a node marks the steps that cover it and brings one into
    // view in the reading shown (the step that establishes the node, else
    // the last that passes through it), and lets go of a pinned step unless
    // the node is on it; the background (null) clears both.
    tapped(target) {
      const id = target ? target.id() : '';
      const nodesOf = (/** @type {HTMLElement} */ li) => (li.dataset.nodes || '').split(' ');
      for (const li of $$('li.step[data-nodes]', facts)) li.classList.toggle('covers', !!id && nodesOf(li).includes(id));
      if (!target || !pinned || !stepElements(v, pinned).contains(target)) pin(null);
      const reading = $$(':scope > .steps', facts).find((l) => !l.hidden);
      if (!id || !reading || !reading.offsetParent) return; // the pane or the Why tab is not showing
      const covering = $$('li.step.covers', reading);
      const best = covering.find((li) => nodesOf(li)[0] === id) || covering[covering.length - 1];
      best?.scrollIntoView({ block: 'nearest', behavior: scrollBehavior() });
    },
  };
}
