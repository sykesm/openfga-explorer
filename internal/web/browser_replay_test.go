// Browser tests of the check graph: the replay, how it moves the view, and
// the granting path.

package web

import (
	"fmt"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// TestBrowserCheckStep: "Step ›" works from the finished result (it starts
// the walk over); every press (and → / ←) moves exactly one counted step and
// visibly changes what is lit, lighting the fold once when the walk goes into
// a folded branch.
func TestBrowserCheckStep(t *testing.T) {
	x, check := foldedCheck(t)
	b := newBrowser(t, x)
	b.open(check)
	b.waitFor("graph", `document.querySelector('#trace-canvas')?._cyreg?.cy?.nodes('.fold').length > 0`)
	b.settled()
	const cy = `document.querySelector('#trace-canvas')._cyreg.cy`
	const count = `document.querySelector('.player .step-count').textContent.match(/\d+/g).map(Number)`
	const lit = `(` + cy + `.nodes('.visiting:visible').map((n) => n.id()).join(','))`
	// A zoom the person set survives stepping, including the last step.
	b.run(chromedp.Evaluate(`void `+cy+`.zoom(1.7)`, nil))
	total := eval[int](b, `(() => { const [i, n] = `+count+`; return i === n ? n : -1; })()`)
	if total <= 0 {
		t.Fatalf("the result should show the finished walk")
	}
	prevLit, sawFold := "", false
	var lits []string
	for want := 1; want <= total; want++ {
		b.run(chromedp.Click(`.player [data-act="step"]`, chromedp.ByQuery))
		if i := eval[[]int](b, count)[0]; i != want {
			t.Fatalf("press %d: the count shows step %d", want, i)
		}
		l := eval[string](b, lit)
		if strings.Contains(l, ",") || l == "" || l == prevLit {
			t.Fatalf("step %d: lit %q after %q; each step should light one new element", want, l, prevLit)
		}
		prevLit = l
		lits = append(lits, l)
		sawFold = sawFold || eval[bool](b, cy+`.nodes('.fold.visiting').length > 0`)
		if want == 1 && !strings.Contains(eval[string](b, `document.querySelector('.player [data-act="play"]').textContent`), "Resume") {
			t.Error("after the first step the replay should be resumable")
		}
	}
	if !sawFold {
		t.Error("stepping into the folded branch never lit the fold")
	}
	// The keys move by the same steps: ← goes back one, → forward one.
	b.run(chromedp.Evaluate(`document.activeElement.blur()`, nil), chromedp.KeyEvent(kb.ArrowLeft))
	if i, l := eval[[]int](b, count)[0], eval[string](b, lit); i != total-1 || l != lits[total-2] {
		t.Errorf("← : step %d lit %q, want step %d lit %q", i, l, total-1, lits[total-2])
	}
	b.run(chromedp.KeyEvent(kb.ArrowRight))
	if i, l := eval[[]int](b, count)[0], eval[string](b, lit); i != total || l != lits[total-1] {
		t.Errorf("→ : step %d lit %q, want step %d lit %q", i, l, total, lits[total-1])
	}
	// One more step finishes the walk.
	b.run(chromedp.Click(`.player [data-act="step"]`, chromedp.ByQuery))
	if eval[bool](b, `document.querySelector('.trace-text .tree').classList.contains('animating')`) {
		t.Error("the walk did not finish")
	}
	// From the finished result, ← shows the last step, then the one before.
	for _, want := range []int{total, total - 1} {
		b.run(chromedp.KeyEvent(kb.ArrowLeft))
		if i, l := eval[[]int](b, count)[0], eval[string](b, lit); i != want || l != lits[want-1] {
			t.Errorf("← from the end: step %d lit %q, want step %d lit %q", i, l, want, lits[want-1])
		}
	}
	// The replay moves by the same steps: each tick counts one and lights a node
	// (never an arrow alone).
	b.run(chromedp.Evaluate(`window.__ticks = []; new MutationObserver(() => window.__ticks.push([`+count+`[0], `+lit+`, document.querySelector('.trace-text .tree').classList.contains('animating')]))
		.observe(document.querySelector('.player .step-count'), { childList: true, characterData: true, subtree: true })`, nil),
		chromedp.Evaluate(`const s = document.querySelector('.player [data-act="speed"]'); s.value = s.max; s.dispatchEvent(new Event('input'))`, nil),
		chromedp.Click(`.player [data-act="final"]`, chromedp.ByQuery), chromedp.Click(`.player [data-act="play"]`, chromedp.ByQuery))
	b.waitFor("replay finished", `!document.querySelector('.trace-text .tree').classList.contains('animating') && window.__ticks.length > 1`)
	ticks := eval[[][]any](b, `window.__ticks`)
	prevStep := 0
	for k, tk := range ticks {
		i := int(tk[0].(float64))
		if running := tk[2].(bool); !running || i == 0 {
			continue
		}
		if tk[1] == "" || i != prevStep+1 {
			t.Errorf("replay tick %d: step %d lit %q after step %d", k, i, tk[1], prevStep)
		}
		prevStep = i
	}
	if prevStep != total {
		t.Errorf("the replay showed %d of %d steps", prevStep, total)
	}
	if z := eval[float64](b, cy+`.zoom()`); z != 1.7 {
		t.Errorf("stepping changed the zoom to %v", z)
	}
	b.checkClean("check step")
}

// TestBrowserTextTraceHighlightWidth: text trace lines that run past the
// side panel keep their highlight (selection, current step, hover) under the
// whole line, at any panel width.
func TestBrowserTextTraceHighlightWidth(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	b.open(`~/check?user=user:eng-002&relation=can_view&object=document:doc-0007&context=` +
		`%7B%22current_time%22%3A%222026-11-24T12%3A00%3A00Z%22%2C%22user_ip%22%3A%2210.1.2.3%22%7D`)
	b.waitFor("text trace", `document.querySelectorAll('#rpanel-trace .tl').length > 0`)
	b.settled()
	b.run(chromedp.Click(`#rtab-trace`, chromedp.ByQuery))
	// Every line box is at least as wide as its own text and the widest line,
	// and no narrower than the pane.
	const uncovered = `(() => { const pane = document.querySelector('#rpanel-trace'); const ls = [...pane.querySelectorAll('.tl')];
		const widest = Math.max(...ls.map((l) => l.scrollWidth));
		return ls.filter((l) => l.getBoundingClientRect().width + 1 < Math.max(widest, pane.clientWidth - 20)).length; })()`
	for _, w := range []int{320, 520} {
		b.run(chromedp.Evaluate(fmt.Sprintf(`document.querySelector('.trace-views').style.setProperty('--pane-w', '%dpx')`, w), nil))
		if !eval[bool](b, `document.querySelector('#rpanel-trace').scrollWidth > document.querySelector('#rpanel-trace').clientWidth`) {
			t.Fatalf("at %dpx the text trace does not overflow; the test needs long lines", w)
		}
		if n := eval[int](b, uncovered); n != 0 {
			t.Errorf("at %dpx, %d lines are narrower than the text they hold", w, n)
		}
	}
	b.checkClean("text trace highlight")
}

// TestBrowserGrantingTuples: with every granting path shown, "N granting
// tuples" highlights those tuples in the graph and the text trace and lists
// them; it switches off again; and the result can go back to the shortest
// explanation.
func TestBrowserGrantingTuples(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	b.open(`~/check?user=user:eng-002&relation=can_view&object=document:doc-0007&order=all&context=` +
		`%7B%22current_time%22%3A%222026-11-24T12%3A00%3A00Z%22%2C%22user_ip%22%3A%2210.1.2.3%22%7D`)
	b.waitFor("graph", `document.querySelector('#trace-canvas')?._cyreg?.cy?.nodes().length > 0`)
	b.settled()
	const cy = `document.querySelector('#trace-canvas')._cyreg.cy`
	const btn = `document.querySelector('#trace-graph [data-act="show-grants"]')`
	n := eval[int](b, `new Set(`+cy+`.edges('.grant').map((e) => e.data('tuple'))).size`)
	if n == 0 {
		t.Fatal("no granting tuples marked in the graph")
	}
	if got := eval[string](b, btn+`?.textContent.trim() || ''`); got != fmt.Sprintf("%d granting tuple%s", n, map[bool]string{true: "", false: "s"}[n == 1]) {
		t.Errorf("button %q, graph marks %d tuples", got, n)
	}

	b.run(chromedp.Click(`#trace-graph [data-act="show-grants"]`, chromedp.ByQuery))
	if !eval[bool](b, btn+`.getAttribute('aria-pressed') === 'true' && `+cy+`.edges('.grant-on').length === `+cy+`.edges('.grant').length`) {
		t.Error("the granting tuples are not highlighted")
	}
	if eval[int](b, `document.querySelectorAll('#rpanel-trace .tl.grant-line').length`) == 0 {
		t.Error("no text trace line is highlighted")
	}
	// The other tuples on the granting paths are labeled and listed too.
	path := eval[int](b, `new Set(`+cy+`.edges('.flowpath').filter((e) => e.data('tuple')).map((e) => e.data('tuple'))).size`)
	if path <= n {
		t.Fatalf("the granting path has %d tuples; the test needs some besides the %d granting ones", path, n)
	}
	if got := eval[int](b, `document.querySelectorAll('#node-detail .grant-list [data-edge]').length`); got != path {
		t.Errorf("the lists have %d tuples, want %d (%d granting)", got, path, n)
	}
	if got := eval[int](b, `document.querySelectorAll('#node-detail .grant-list')[0].querySelectorAll('[data-edge]').length`); got != n {
		t.Errorf("the granting list has %d tuples, want %d", got, n)
	}
	if eval[int](b, cy+`.edges('.tuple-on').length`) == 0 {
		t.Error("the other path tuples are not labeled")
	}
	// Picking one from the list finds it in the graph.
	b.run(chromedp.Click(`#node-detail .grant-list [data-edge]`, chromedp.ByQuery))
	if !eval[bool](b, ``+cy+`.getElementById(document.querySelector('#node-detail [data-edge]').dataset.edge).hasClass('hl')`) {
		t.Error("the chosen tuple is not highlighted")
	}

	b.run(chromedp.Click(`#trace-graph [data-act="show-grants"]`, chromedp.ByQuery))
	if !eval[bool](b, btn+`.getAttribute('aria-pressed') === 'false' && `+cy+`.edges('.grant-on, .tuple-on').length === 0 && !document.querySelector('.tl.grant-line, .tl.tuple-line, .grant-list')`) {
		t.Error("switching off left highlights behind")
	}

	// Back to the shortest explanation.
	b.run(chromedp.Click(`#trace-graph [data-act="order"][data-order="guided"]`, chromedp.ByQuery))
	b.waitFor("shortest explanation", `document.querySelector('.order-seg [data-order="guided"]')?.getAttribute('aria-pressed') === 'true'`)
	if !strings.Contains(eval[string](b, `location.search`), "order=guided") {
		t.Error("URL does not record the order")
	}
	b.checkClean("granting tuples")
}

// TestBrowserTraceReplacedMidReplay: a result replaced while its walk is
// replaying stops replaying; it does not drive the new result's controls.
func TestBrowserTraceReplacedMidReplay(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	b.open("~/check")
	// Replay on load, slowly (reduced motion turns it off by default).
	b.run(chromedp.Evaluate(`localStorage.setItem('fgax.autoplay', 'true'); localStorage.setItem('fgax.speed', '1')`, nil))
	b.open(`~/check?user=user:eng-002&relation=can_view&object=document:doc-0007`)
	b.waitFor("replaying", `document.querySelector('.player [data-act="play"]')?.textContent.includes('Pause')`)
	// Run it again, this time without a replay.
	b.run(chromedp.Evaluate(`localStorage.setItem('fgax.autoplay', 'false'); document.querySelector('fga-trace').dataset.old = '1'; htmx.trigger('#check-form', 'submit')`, nil))
	b.waitFor("new result", `document.querySelector('fga-trace:not([data-old]) .player .step-count')?.textContent`)
	b.settled()
	const controls = `document.querySelector('.player [data-act="play"]').textContent + ' | ' + document.querySelector('.player .step-count').textContent`
	first := eval[string](b, controls)
	b.run(chromedp.Sleep(1500 * time.Millisecond)) // several steps of the old replay
	if got := eval[string](b, controls); got != first || !strings.HasPrefix(got, "▶ Replay walk") {
		t.Errorf("the new result's controls changed from %q to %q: the old replay is still running", first, got)
	}
	b.checkClean("replaced mid-replay")
}

// TestBrowserTwoTraces: each <fga-trace> works from its own parts, so a
// second one on the page draws itself, and its controls drive its own replay
// without touching the first.
func TestBrowserTwoTraces(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	b.open("~/check")
	b.run(chromedp.Evaluate(`localStorage.setItem('fgax.autoplay', 'false')`, nil))
	b.open(`~/check?user=user:eng-002&relation=can_view&object=document:doc-0007`)
	b.waitFor("result", `document.querySelector('fga-trace .player .step-count')?.textContent`)
	b.settled()
	b.run(chromedp.Evaluate(`{
		const c = document.createElement('div');
		c.id = 'second';
		// A copy of the trace as the server sent it: without the drawn graph.
		const copy = document.querySelector('fga-trace').cloneNode(true);
		const canvas = copy.querySelector('#trace-canvas');
		canvas.replaceChildren();
		canvas.removeAttribute('style');
		canvas.className = 'canvas';
		c.append(copy);
		document.querySelector('#check-result').after(c);
	}`, nil))
	b.waitFor("second trace drawn", `document.querySelector('#second fga-trace')?.view?.cy.nodes().length > 0`)
	const counts = `[...document.querySelectorAll('fga-trace .player .step-count')].map((e) => e.textContent)`
	before := eval[[]string](b, counts)
	if len(before) != 2 || before[0] != before[1] {
		t.Fatalf("step counts %v: want two finished replays", before)
	}
	// Step the second trace from its start: only its count changes.
	b.run(chromedp.Click(`#second .player [data-act="play"]`, chromedp.ByQuery))
	b.run(chromedp.Click(`#second .player [data-act="step"]`, chromedp.ByQuery))
	after := eval[[]string](b, counts)
	if after[0] != before[0] || after[1] == before[1] {
		t.Errorf("step counts %v → %v: the second trace's controls should drive only its own replay", before, after)
	}
	b.checkClean("two traces")
}

// Re-running a check (e.g. "Show model order") and replaying it keeps the
// layout still: the new views take the old sizes in their first frame, and
// the player bar and status keep their size whether playing or finished.
func TestBrowserTraceRerunStable(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	b.run(emulation.SetEmulatedMedia().WithFeatures([]*emulation.MediaFeature{{Name: "prefers-reduced-motion", Value: "no-preference"}}))
	b.open(`~/check?user=user:eng-002&relation=can_view&object=document:doc-0007&context=` +
		`%7B%22current_time%22%3A%222026-11-24T12%3A00%3A00Z%22%2C%22user_ip%22%3A%2210.1.2.3%22%7D`)
	b.waitFor("result", `document.querySelector('#check-result .verdict')`)
	b.run(chromedp.Evaluate(`document.querySelector('.player [data-act="final"]').click()`, nil), chromedp.Sleep(300*time.Millisecond))
	b.run(chromedp.Evaluate(`window.__shifts = []; window.__sizes = {};
		new PerformanceObserver((l) => l.getEntries().forEach((e) => { if (!e.hadRecentInput) __shifts.push(e.value.toFixed(3) + ' ' +
			(e.sources || []).map((s) => s.node?.id || s.node?.className || s.node?.nodeName).join(', ')); })).observe({ type: 'layout-shift' });
		const watch = () => { for (const sel of ['#rpanel-trace', '.player', '.player-line', '#trace-canvas']) {
				const el = document.querySelector(sel); if (!el) continue;
				(__sizes[sel] ||= new Set()).add(Math.round(el.getBoundingClientRect().height)); }
			if (!window.__stop) requestAnimationFrame(watch); };
		requestAnimationFrame(watch);
		document.querySelector('[data-act="order"][data-order="model"]').click();`, nil))
	b.waitFor("replay", `/step [1-9]/.test(document.querySelector('.player .step-count')?.textContent || '') && document.querySelector('.player [data-act="play"]').textContent.includes('Pause')`)
	b.run(chromedp.Sleep(300*time.Millisecond), chromedp.Evaluate(`document.querySelector('.player [data-act="final"]').click()`, nil), chromedp.Sleep(400*time.Millisecond))
	var got struct {
		Shifts []string
		Sizes  map[string][]int
	}
	b.run(chromedp.Evaluate(`window.__stop = true; ({ Shifts: __shifts, Sizes: Object.fromEntries(Object.entries(__sizes).map(([k, v]) => [k, [...v]])) })`, &got))
	if len(got.Shifts) > 0 {
		t.Errorf("layout shifted while re-running and replaying: %q", got.Shifts)
	}
	for sel, hs := range got.Sizes {
		lo, hi := hs[0], hs[0]
		for _, h := range hs {
			lo, hi = min(lo, h), max(hi, h)
		}
		if hi-lo > 1 {
			t.Errorf("%s changed height while re-running and replaying: %v", sel, hs)
		}
	}
	b.checkClean("rerun")
}

// TestBrowserCheckReadableZoom: a granting path too long to show readably in
// the graph is shown from its top (the object) at a readable zoom rather
// than shrunk to fit; "Fit all" still shows everything.
func TestBrowserCheckReadableZoom(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	b.run(emulation.SetDeviceMetricsOverride(1280, 720, 1, false))
	b.open(`~/check?user=user:eng-002&relation=can_view&object=document:doc-0007&context=` +
		`%7B%22current_time%22%3A%222026-11-24T12%3A00%3A00Z%22%2C%22user_ip%22%3A%2210.1.2.3%22%7D`)
	b.waitFor("graph", `document.querySelector('#trace-canvas')?._cyreg?.cy?.nodes().length > 0`)
	b.settled()
	b.run(chromedp.Evaluate(`document.querySelector('.player [data-act="final"]').click()`, nil), chromedp.Sleep(700*time.Millisecond))
	// On a laptop the replay bar is one row: the exports are in its More menu.
	if got := eval[string](b, `[document.querySelectorAll('.player-opts [data-act="copy-md"], .player-opts [data-act="png"]').length,
		[...document.querySelector('.player').children].every((c) => Math.abs(c.getBoundingClientRect().top - document.querySelector('.player [data-act="play"]').getBoundingClientRect().top) < 8)].join(' ')`); got != "2 true" {
		t.Errorf("replay bar (exports in More, one row): %q", got)
	}
	const cy = `document.querySelector('#trace-canvas')._cyreg.cy`
	// The path does not fit readably here (else this test checks nothing).
	if fit := eval[float64](b, `(() => { const c = `+cy+`, bb = c.elements('.flowpath').boundingBox(); return Math.min((c.width() - 120) / bb.w, (c.height() - 120) / bb.h); })()`); fit >= 0.8 {
		t.Fatalf("the granting path fits at zoom %.2f; make the screen smaller", fit)
	}
	got := eval[string](b, `(() => { const c = `+cy+`, r = c.nodes('.root').renderedBoundingBox();
		return [c.zoom() >= 0.8 - 1e-6, r.y1 >= 0 && r.y2 <= c.height() / 3, r.x1 >= 0 && r.x2 <= c.width()].join(' '); })()`)
	if got != "true true true" {
		t.Errorf("readable framing: %q (zoom ≥ 0.8 | object near the top | object in view)", got)
	}
	// A note says part of the graph is out of view; its Fit all shows
	// everything, whatever the zoom, and the note goes.
	b.waitFor("note", `!document.querySelector('.graph-note').hidden`)
	b.run(chromedp.Click(`.graph-note [data-act="fit"]`, chromedp.ByQuery))
	if !eval[bool](b, `(() => { const c = `+cy+`, bb = c.elements(':visible').renderedBoundingBox(); return bb.y1 >= -1 && bb.y2 <= c.height() + 1 && c.zoom() < 0.8; })()`) {
		t.Error("Fit all should show the whole graph")
	}
	b.waitFor("note gone", `document.querySelector('.graph-note').hidden`)
	b.checkClean("readable zoom")
}

// TestBrowserCheckScrub: the replay goes back as well as forward. The
// scrubber shows the walk as it stood after any step, exactly as stepping
// there does; ‹ goes back one step; the far end is the finished result.
func TestBrowserCheckScrub(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	b.open(`~/check?user=user:eng-002&relation=can_view&object=document:doc-0007&context=` +
		`%7B%22current_time%22%3A%222026-11-24T12%3A00%3A00Z%22%2C%22user_ip%22%3A%2210.1.2.3%22%7D`)
	b.waitFor("graph", `document.querySelector('#trace-canvas')?._cyreg?.cy?.nodes().length > 0`)
	b.settled()
	b.run(chromedp.Evaluate(`document.querySelector('.player [data-act="final"]').click()`, nil))
	const scrub = `document.querySelector('.player [data-act="scrub"]')`
	const count = `document.querySelector('.player .step-count').textContent`
	// What the graph and text trace show: the nodes walked so far, and the current one.
	const state = `(() => { const c = document.querySelector('#trace-canvas')._cyreg.cy;
		return [c.nodes().not('.pending').map((n) => n.id()).sort().join(','), c.nodes('.visiting').map((n) => n.id()).join(','),
			[...document.querySelectorAll('#rpanel-trace .tl.cur')].map((l) => l.dataset.node).join(',')].join(' | '); })()`
	n := eval[int](b, `+`+scrub+`.max`)
	if n < 4 || eval[int](b, `+`+scrub+`.value`) != n {
		t.Fatalf("finished: scrubber at %s of %d", eval[string](b, scrub+`.value`), n)
	}
	// Step to step 3 from the start, then scrub there from the end: the same.
	b.run(chromedp.Evaluate(scrub+`.value = 0; `+scrub+`.dispatchEvent(new Event('input'))`, nil))
	for range 3 {
		b.run(chromedp.Click(`.player [data-act="step"]`, chromedp.ByQuery))
	}
	stepped, steppedCount := eval[string](b, state), eval[string](b, count)
	b.run(chromedp.Evaluate(scrub+`.value = `+scrub+`.max; `+scrub+`.dispatchEvent(new Event('input'))`, nil))
	b.run(chromedp.Evaluate(scrub+`.value = 3; `+scrub+`.dispatchEvent(new Event('input'))`, nil))
	if got := eval[string](b, state); got != stepped || eval[string](b, count) != steppedCount {
		t.Errorf("scrubbed to step 3:\n %s (%s)\nstepped to step 3:\n %s (%s)", got, eval[string](b, count), stepped, steppedCount)
	}
	if !strings.HasPrefix(steppedCount, "step 3 /") {
		t.Errorf("step count %q", steppedCount)
	}
	// ‹ goes back one step, and the scrubber follows.
	b.run(chromedp.Click(`.player [data-act="back"]`, chromedp.ByQuery))
	if got := eval[string](b, count+` + ' ' + `+scrub+`.value`); !strings.HasPrefix(got, "step 2 /") || !strings.HasSuffix(got, " 2") {
		t.Errorf("after ‹: %q", got)
	}
	// The far end is the finished result: nothing pending, the replay done.
	b.run(chromedp.Evaluate(scrub+`.value = `+scrub+`.max; `+scrub+`.dispatchEvent(new Event('input'))`, nil))
	if got := eval[string](b, `document.querySelector('#trace-canvas')._cyreg.cy.nodes('.pending').length + ' ' + document.querySelector('.player [data-act="play"]').textContent`); got != "0 ▶ Replay walk" {
		t.Errorf("at the end: %q (pending nodes, play button)", got)
	}
	b.checkClean("scrub")
}

// TestBrowserCheckWalkingEdge: the replay marks the edge it just followed
// (into the node being evaluated), one at a time; its dashes move while
// playing, but not with reduced motion; finishing clears it.
func TestBrowserCheckWalkingEdge(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	b.run(emulation.SetEmulatedMedia().WithFeatures([]*emulation.MediaFeature{{Name: "prefers-reduced-motion", Value: "no-preference"}}))
	b.open(`~/check?user=user:eng-002&relation=can_view&object=document:doc-0007&context=` +
		`%7B%22current_time%22%3A%222026-11-24T12%3A00%3A00Z%22%2C%22user_ip%22%3A%2210.1.2.3%22%7D`)
	b.waitFor("graph", `document.querySelector('#trace-canvas')?._cyreg?.cy?.nodes().length > 0`)
	b.settled()
	const cy = `document.querySelector('#trace-canvas')._cyreg.cy`
	// Stepping: one walking edge, into the node being evaluated.
	b.run(chromedp.Evaluate(`document.querySelector('.player [data-act="final"]').click()`, nil))
	for range 3 {
		b.run(chromedp.Click(`.player [data-act="step"]`, chromedp.ByQuery))
	}
	if got := eval[string](b, `(() => { const c = `+cy+`, w = c.edges('.walking'); return w.length + ' ' + (w.length === 1 && w.target().same(c.nodes('.visiting'))); })()`); got != "1 true" {
		t.Errorf("walking edges while stepping (count, into the node evaluated): %q", got)
	}
	// Playing: the dashes move.
	const offset = cy + `.edges('.walking').style('line-dash-offset')`
	b.run(chromedp.Evaluate(`localStorage.setItem('fgax.speed', '1'); document.querySelector('.player [data-act="speed"]').value = 1; document.querySelector('.player [data-act="speed"]').dispatchEvent(new Event('input')); document.querySelector('.player [data-act="play"]').click()`, nil))
	b.waitFor("moving dashes", cy+`.edges('.walking').length === 1 && parseFloat(`+offset+`) !== 0`)
	// Reduced motion: still marked, but the dashes stay put.
	b.run(chromedp.Evaluate(`document.querySelector('.player [data-act="play"]').click()`, nil)) // pause
	b.run(emulation.SetEmulatedMedia().WithFeatures([]*emulation.MediaFeature{{Name: "prefers-reduced-motion", Value: "reduce"}}))
	b.run(chromedp.Click(`.player [data-act="step"]`, chromedp.ByQuery), chromedp.Evaluate(`document.querySelector('.player [data-act="play"]').click()`, nil), chromedp.Sleep(400*time.Millisecond))
	if got := eval[string](b, `(() => { const w = `+cy+`.edges('.walking'); return w.length ? String(parseFloat(w.style('line-dash-offset'))) : 'none'; })()`); got != "0" && got != "none" {
		t.Errorf("with reduced motion the walking edge's dashes moved (offset %s)", got)
	}
	// Finishing clears it.
	b.run(chromedp.Evaluate(`document.querySelector('.player [data-act="final"]').click()`, nil))
	if n := eval[int](b, cy+`.edges('.walking').length`); n != 0 {
		t.Errorf("%d walking edges after finishing", n)
	}
	b.checkClean("walking edge")
}

// TestBrowserCheckObjectChips: the granting path names each object it moves
// through, in order, with a chip on the spine where it crosses into it,
// shown only zoomed out (close up, the node labels name the objects); the
// chips are not steps (the replay leaves them alone) and not controls, and
// laying the graph out again (opening a fold) does not repeat them.
func TestBrowserCheckObjectChips(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	b.open(`~/check?user=user:eng-002&relation=can_view&object=document:doc-0007&context=` +
		`%7B%22current_time%22%3A%222026-11-24T12%3A00%3A00Z%22%2C%22user_ip%22%3A%2210.1.2.3%22%7D`)
	b.waitFor("graph", `document.querySelector('#trace-canvas')?._cyreg?.cy?.nodes().length > 0`)
	b.settled()
	const cy = `document.querySelector('#trace-canvas')._cyreg.cy`
	const chips = cy + `.nodes('.objtag').sort((a, b) => a.position('y') - b.position('y')).map((n) => n.data('label')).join(' > ')`
	want := "document:doc-0007 > folder:design-docs > folder:platform > folder:engineering > folder:root > group:eng"
	if got := eval[string](b, chips); got != want {
		t.Errorf("chips: %q, want %q", got, want)
	}
	// Each sits on the spine, above the first node of its object.
	if !eval[bool](b, `(() => { const c = `+cy+`; return c.nodes('.objtag').every((t) => { const n = c.getElementById(t.id().slice(7)); return Math.abs(t.position('x') - n.position('x')) < 1 && t.position('y') < n.position('y'); }); })()`) {
		t.Error("a chip is off the spine or below its object's first node")
	}
	// Hidden close up (the graph opens at a readable zoom); shown zoomed out.
	const shown = cy + `.nodes('.objtag').map((n) => n.style('visibility')).join(' ')`
	if got := eval[string](b, shown); strings.Contains(got, "visible") {
		t.Errorf("chips at a readable zoom: %q, want hidden", got)
	}
	b.run(chromedp.Evaluate(`void `+cy+`.zoom(0.3)`, nil))
	if got := eval[string](b, shown); strings.Contains(got, "hidden") {
		t.Errorf("chips zoomed out: %q, want visible", got)
	}
	// Not steps: replaying leaves them as they are. Not controls.
	b.run(chromedp.Evaluate(`document.querySelector('.player [data-act="step"]').click()`, nil))
	if got := eval[string](b, `(() => { const t = `+cy+`.nodes('.objtag'); return t.filter('.pending').length + ' ' + t.every((n) => n.style('events') === 'no'); })()`); got != "0 true" {
		t.Errorf("chips while replaying (pending count, not interactive): %q", got)
	}
	// Opening every fold lays the graph out again: the same chips, once each.
	b.run(chromedp.Evaluate(`(() => { const c = `+cy+`; c.nodes('.fold').forEach((f) => f.emit('tap')); })()`, nil))
	if got := eval[string](b, chips); got != want {
		t.Errorf("chips after re-layout: %q", got)
	}
	if got := eval[string](b, shown); strings.Contains(got, "hidden") {
		t.Errorf("chips re-laid out while zoomed out: %q, want visible", got)
	}
	b.checkClean("object chips")
}

// TestBrowserCheckReplayFollows: while the walk replays, the graph pans to
// keep the node being evaluated in view, without changing the zoom; once
// the person drags the graph, the replay leaves the view to them.
func TestBrowserCheckReplayFollows(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	b.run(emulation.SetDeviceMetricsOverride(1280, 720, 1, false)) // a long path: not all in view
	b.run(emulation.SetEmulatedMedia().WithFeatures([]*emulation.MediaFeature{{Name: "prefers-reduced-motion", Value: "no-preference"}}))
	b.open(`~/check?user=user:eng-002&relation=can_view&object=document:doc-0007&context=` +
		`%7B%22current_time%22%3A%222026-11-24T12%3A00%3A00Z%22%2C%22user_ip%22%3A%2210.1.2.3%22%7D`)
	b.waitFor("graph", `document.querySelector('#trace-canvas')?._cyreg?.cy?.nodes().length > 0`)
	b.settled()
	const cy = `document.querySelector('#trace-canvas')._cyreg.cy`
	// Slowest speed, then replay from the start.
	b.run(chromedp.Evaluate(`(() => { const s = document.querySelector('.player [data-act="speed"]'); s.value = 1; s.dispatchEvent(new Event('input'));
		document.querySelector('.player [data-act="final"]').click(); document.querySelector('.player [data-act="play"]').click(); })()`, nil))
	zoom := eval[float64](b, cy+`.zoom()`)
	// In view: the node being evaluated is inside the visible graph.
	const inView = `(() => { const c = ` + cy + `, n = c.nodes('.visiting'); if (!n.length) return true; const e = c.extent(), p = n.position();
		return p.x >= e.x1 && p.x <= e.x2 && p.y >= e.y1 && p.y <= e.y2; })()`
	out := 0
	for range 8 {
		b.run(chromedp.Sleep(500 * time.Millisecond))
		if !eval[bool](b, inView) {
			out++
		}
		if z := eval[float64](b, cy+`.zoom()`); math.Abs(z-zoom) > 1e-9 {
			t.Fatalf("the replay changed the zoom from %v to %v", zoom, z)
		}
	}
	if out > 1 { // at most one sample may catch a pan mid-way
		t.Errorf("the node being evaluated was out of view in %d of 8 samples", out)
	}
	// The person drags the graph: from then on the replay leaves the view alone.
	b.run(chromedp.Evaluate(`void `+cy+`.panBy({ x: 400, y: -2000 }).emit('dragpan')`, nil))
	pan := eval[string](b, `JSON.stringify(`+cy+`.pan())`)
	b.run(chromedp.Sleep(1500 * time.Millisecond))
	if got := eval[string](b, `JSON.stringify(`+cy+`.pan())`); got != pan {
		t.Errorf("after the person moved the graph, the replay moved it (%s → %s)", pan, got)
	}
	b.checkClean("replay follows")
}

// TestBrowserCheckReplayClearsSelection: the replay takes over the graph.
// Stepping, playing, or scrubbing closes the selected node's card and lets
// go of a pinned Why step, so neither covers what the replay shows.
func TestBrowserCheckReplayClearsSelection(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	b.open(`~/check?user=user:eng-002&relation=can_view&object=document:doc-0007&context=` +
		`%7B%22current_time%22%3A%222026-11-24T12%3A00%3A00Z%22%2C%22user_ip%22%3A%2210.1.2.3%22%7D`)
	b.waitFor("graph", `document.querySelector('#trace-canvas')?._cyreg?.cy?.nodes().length > 0 && document.querySelector('.facts li.step .step-loc')`)
	b.settled()
	const cy = `document.querySelector('#trace-canvas')._cyreg.cy`
	const card = `getComputedStyle(document.querySelector('#node-detail')).display !== 'none'`
	const state = `[` + card + `, ` + cy + `.nodes(':selected').length, document.querySelectorAll('.facts li.step.pinned').length].join(' ')`
	b.run(chromedp.Evaluate(`document.querySelector('.player [data-act="final"]').click()`, nil))
	// A node's card, then Step.
	b.run(chromedp.Evaluate(`void `+cy+`.nodes('.root').emit('tap')`, nil))
	if got := eval[string](b, state); got != "true 0 0" && got != "true 1 0" {
		t.Fatalf("after tapping a node (card, selected, pinned): %q", got)
	}
	b.run(chromedp.Click(`.player [data-act="step"]`, chromedp.ByQuery))
	if got := eval[string](b, state); got != "false 0 0" {
		t.Errorf("after Step (card, selected, pinned): %q, want the card closed", got)
	}
	// A pinned step, then Replay.
	b.run(chromedp.Evaluate(`document.querySelectorAll('.facts ol.steps[data-reading="up"] > li.step')[2].querySelector('.step-loc').click()`, nil))
	if got := eval[string](b, state); got != "true 1 1" {
		t.Fatalf("after pinning a step (card, selected, pinned): %q", got)
	}
	b.run(chromedp.Click(`.player [data-act="play"]`, chromedp.ByQuery))
	if got := eval[string](b, state); got != "false 0 0" {
		t.Errorf("after Replay (card, selected, pinned): %q, want all cleared", got)
	}
	// And the scrubber.
	b.run(chromedp.Evaluate(`document.querySelector('.player [data-act="play"]').click(); void `+cy+`.nodes('.root').emit('tap')`, nil))
	b.run(chromedp.Evaluate(`(() => { const s = document.querySelector('.player [data-act="scrub"]'); s.value = 2; s.dispatchEvent(new Event('input')); })()`, nil))
	if got := eval[string](b, state); got != "false 0 0" {
		t.Errorf("after scrubbing (card, selected, pinned): %q", got)
	}
	b.checkClean("replay clears selection")
}

// TestBrowserChoosingPausesReplay: choosing something in the graph while the
// walk replays (a Why step's ◎, a node, the granting tuples) pauses the
// replay, which once kept repainting over the choice; Play resumes it.
func TestBrowserChoosingPausesReplay(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	b.open("~/check")
	// Replay on load, slowly (reduced motion turns it off by default).
	b.run(chromedp.Evaluate(`localStorage.setItem('fgax.autoplay', 'true'); localStorage.setItem('fgax.speed', '1')`, nil))
	b.open(`~/check?user=user:eng-002&relation=can_view&object=document:doc-0007`)
	const playing = `document.querySelector('.player [data-act="play"]')?.textContent.includes('Pause')`
	const play = `document.querySelector('.player [data-act="play"]').click()`
	choices := map[string]string{
		"a Why step":          `document.querySelector('#rpanel-why li.step[data-nodes] > .step-loc').click()`,
		"a node in the graph": `(() => { const n = document.querySelector('#trace-canvas')._cyreg.cy.nodes(':visible')[2]; n.emit('tap'); })()`,
		"a text trace line":   `document.querySelector('#rtab-trace').click(); document.querySelector('.trace-text .tl[data-node]').click()`,
	}
	for what, choose := range choices {
		b.waitFor("replaying before "+what, playing)
		b.run(chromedp.Evaluate(choose, nil))
		b.run(chromedp.Sleep(200 * time.Millisecond))
		if eval[bool](b, playing) {
			t.Errorf("choosing %s did not pause the replay", what)
		}
		step := eval[string](b, `document.querySelector('.player .step-count').textContent`)
		b.run(chromedp.Sleep(600 * time.Millisecond))
		if got := eval[string](b, `document.querySelector('.player .step-count').textContent`); got != step {
			t.Errorf("after choosing %s the replay moved on (%q → %q)", what, step, got)
		}
		b.run(chromedp.Evaluate(`document.querySelector('#rtab-why').click(); `+play, nil)) // resume
	}
	b.checkClean("choosing pauses the replay")
}

// TestBrowserChoosingStillsPathFlow: the granting path's flowing dashes and
// travelling glow stop when the person chooses something to look at (a Why
// step's ◎, a node), and the path stays marked. They once kept pulsing
// over the choice.
func TestBrowserChoosingStillsPathFlow(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	b.open("~/check")
	b.run(chromedp.Evaluate(`localStorage.setItem('fgax.autoplay', 'false')`, nil))
	b.run(emulation.SetEmulatedMedia().WithFeatures([]*emulation.MediaFeature{{Name: "prefers-reduced-motion", Value: "no-preference"}}))
	const flow = `document.querySelector('fga-trace').view.player.flow`
	const glow = `[...` + flow + `.nodes].map((n) => n.style('underlay-opacity')).join()`
	choices := map[string]string{
		"a Why step": `document.querySelector('#rpanel-why li.step[data-nodes] > .step-loc').click()`,
		"a node":     `document.querySelector('#trace-canvas')._cyreg.cy.nodes('.flowpath')[1].emit('tap')`,
	}
	for what, choose := range choices {
		b.open(`~/check?user=user:eng-002&relation=can_view&object=document:doc-0007`)
		b.waitFor("path flowing", `!!document.querySelector('fga-trace')?.view && `+flow+`.raf !== 0`)
		b.run(chromedp.Evaluate("void "+choose, nil))
		b.run(chromedp.Sleep(100 * time.Millisecond))
		if eval[bool](b, flow+`.raf !== 0`) {
			t.Errorf("after choosing %s the granting path is still animating", what)
		}
		before := eval[string](b, glow)
		b.run(chromedp.Sleep(400 * time.Millisecond))
		if after := eval[string](b, glow); after != before {
			t.Errorf("after choosing %s the glow still moves (%s → %s)", what, before, after)
		}
		if !eval[bool](b, flow+`.edges.every((e) => e.hasClass('flow'))`) {
			t.Errorf("after choosing %s the granting path is no longer marked", what)
		}
	}
	b.checkClean("choosing stills the path")
}
