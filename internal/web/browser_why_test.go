// Browser tests of the check's Why steps: their readings and their links to
// the graph.

package web

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/chromedp"
	"github.com/chromedp/chromedp/kb"
)

// The "Why" list reads from the user up to the object, one step per line,
// each with the tuples and model rules it rests on.
func TestBrowserCheckWhyKinds(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	b.open(`~/check?user=user:eng-002&relation=can_view&object=document:doc-0007&context=` +
		`%7B%22current_time%22%3A%222026-11-24T12%3A00%3A00Z%22%2C%22user_ip%22%3A%2210.1.2.3%22%7D`)
	b.waitFor("result", `document.querySelector('#check-result .facts')`)
	b.run(chromedp.Evaluate(`void 0`, nil))
	sum := eval[string](b, `document.querySelector('.facts .facts-sum').textContent.trim()`)
	m := regexp.MustCompile(`^(\d+) steps?, from (\d+) tuples?$`).FindStringSubmatch(sum)
	if m == nil {
		t.Fatalf("summary %q does not count steps and tuples", sum)
	}
	counts := eval[string](b, `document.querySelectorAll('.facts ol.steps[data-reading="up"] > li.step').length + ' ' +
		new Set([...document.querySelectorAll('.facts ol.steps[data-reading="up"] .ev-tuple code.tup')].map((c) => c.textContent)).size`)
	if counts != m[1]+" "+m[2] {
		t.Errorf("summary %q, list has %s (steps tuples)", sum, counts)
	}
	steps := eval[[]string](b, `[...document.querySelectorAll('.facts ol.steps[data-reading="up"] > li.step > .ft')].map((e) => e.textContent)`)
	if len(steps) < 2 || steps[0] != "user:eng-002 has member on group:eng" || !strings.Contains(steps[len(steps)-1], "has can_view on document:doc-0007") {
		t.Errorf("steps do not run from the user to the object: %q", steps)
	}
	// step finds the step whose text matches, and runs expr on it (as s).
	step := func(re, expr string) string {
		return eval[string](b, `(() => { const s = [...document.querySelectorAll('.facts ol.steps[data-reading="up"] > li.step')]
			.find((l) => new RegExp(`+"`"+re+"`"+`).test(l.querySelector('.ft').textContent));
			return s ? String(`+expr+`) : 'no step'; })()`)
	}
	// Inheriting through a parent rests on the parent tuple and the rule.
	if got := step(`has viewer on folder:engineering`, `[...s.querySelectorAll('.ev')].map((e) => e.dataset.kind).join(' ')`); got != "tuple rule" {
		t.Errorf("inherited step rests on %q, want a tuple and a rule", got)
	}
	// A tuple is shown as stored, Zanzibar style.
	if got := step(`has viewer on folder:root`, `s.querySelector('.ev-tuple code.tup')?.textContent`); got != "folder:root#viewer@group:eng#member" {
		t.Errorf("tuple shows %q", got)
	}
	// The first mention of a relation shows its definition, with the part
	// used set off; later mentions show only that part.
	if got := step(`has viewer on document:doc-0007`, `s.querySelector('.ev-rule .fref b')?.textContent`); got != "viewer from parent" {
		t.Errorf("document#viewer highlights %q", got)
	}
	if got := step(`has viewer on folder:design-docs`, `s.querySelector('.ev-rule .fref code')?.textContent`); got != "= … viewer from parent" {
		t.Errorf("a later folder#viewer mention shows %q", got)
	}
	if got := step(`has “member from org” on document:doc-0007`, `s.querySelector('.ev-rule .fref')?.textContent.trim()`); got != "document#can_view = (viewer and member from org) but not blocked from org" {
		t.Errorf("document#can_view mention shows %q", got)
	}
	// Every piece of evidence links to its relation in Explore, and every
	// chip explains its kind.
	if n := eval[int](b, `[...document.querySelectorAll('.facts ol.steps[data-reading="up"] .ev')].filter((e) => !e.querySelector('.fref a[href*="/explore?"]') || !e.querySelector('.fk[title]')).length`); n != 0 {
		t.Errorf("%d pieces of evidence without a link or chip tooltip", n)
	}
	// The step is what you read; the evidence is smaller.
	if !eval[bool](b, `parseFloat(getComputedStyle(document.querySelector('.facts ol.steps[data-reading="up"] > li.step > .ft')).fontSize) > parseFloat(getComputedStyle(document.querySelector('.facts ol.steps[data-reading="up"] .ev')).fontSize)`) {
		t.Error("the evidence should be smaller than its step")
	}
	// Every kind's chip is the same width.
	widths := eval[string](b, `[...new Set([...document.querySelectorAll('.facts ol.steps[data-reading="up"] .fk')].map((e) => e.getBoundingClientRect().width.toFixed(1)))].join(' ')`)
	if strings.Contains(widths, " ") || widths == "0.0" {
		t.Errorf("chips differ in width: %q", widths)
	}
	// The other reading: from the object down to the user, nested; the choice
	// is remembered.
	b.run(chromedp.Click(`.reading-seg [value="down"]`, chromedp.ByQuery))
	down := eval[string](b, `[document.querySelector('.facts ol.steps[data-reading="up"]').hidden, document.querySelector('.facts ul.steps-down').hidden,
		document.querySelector('.facts ul.steps-down > li > .ft').textContent,
		document.querySelector('.facts ul.steps-down > li > ul.steps-down > li > .ft')?.textContent].join(' | ')`)
	if down != "true | false | user:eng-002 has can_view on document:doc-0007, because they have what it needs and do not have “blocked from org” | user:eng-002 has both viewer and “member from org” on document:doc-0007" {
		t.Errorf("object-to-user reading: %q", down)
	}
	b.open(`~/check?user=user:eng-002&relation=can_view&object=document:doc-0007&context=` +
		`%7B%22current_time%22%3A%222026-11-24T12%3A00%3A00Z%22%2C%22user_ip%22%3A%2210.1.2.3%22%7D`)
	b.waitFor("remembered reading", `document.querySelector('.facts ul.steps-down')?.hidden === false && document.querySelector('.facts ol.steps[data-reading="up"]').hidden`)
	b.checkClean("why kinds")
}

// Pointing at a "Why" step lights up its path in the graph; its ◎ button
// pins it and selects the node it establishes; selecting a node marks the
// steps that cover it.
func TestBrowserCheckStepGraph(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	b.open(`~/check?user=user:eng-002&relation=can_view&object=document:doc-0007&context=` +
		`%7B%22current_time%22%3A%222026-11-24T12%3A00%3A00Z%22%2C%22user_ip%22%3A%2210.1.2.3%22%7D`)
	b.waitFor("graph", `document.querySelector('#trace-canvas')?._cyreg?.cy?.nodes().length > 0 && document.querySelector('.facts')`)
	b.run(chromedp.Evaluate(`document.querySelector('.player [data-act="final"]').click(); void 0`, nil))
	const cy = `document.querySelector('#trace-canvas')._cyreg.cy`
	const li = `[...document.querySelectorAll('.facts ol.steps[data-reading="up"] > li.step')].find((l) => l.querySelector('.ft').textContent.includes('has viewer on folder:root'))`
	if n := eval[string](b, `[...document.querySelectorAll('.facts li.step:not([data-nodes]) > .ft')].map((e) => e.textContent).join(' / ')`); n != "" {
		t.Errorf("steps without graph nodes: %s", n) // a repeat ("see above") points at the graph too
	}
	// Hover: the step's nodes and the edges joining them, nothing else.
	lit := `(() => { const c = ` + cy + `; return [c.nodes('.step-on').map((n) => n.id()).sort().join(' '), c.edges('.step-on').length].join(' | '); })()`
	want := eval[string](b, `(() => { const ids = (`+li+`).dataset.nodes.split(' '); return [ids.slice().sort().join(' '), ids.length - 1].join(' | '); })()`)
	b.run(chromedp.Evaluate(`(`+li+`).querySelector('.ft').dispatchEvent(new MouseEvent('mouseover', { bubbles: true }))`, nil))
	if got := eval[string](b, lit); got != want {
		t.Errorf("hovering lights %q, want %q", got, want)
	}
	b.run(chromedp.Evaluate(`document.querySelector('.facts').dispatchEvent(new MouseEvent('mouseleave'))`, nil))
	if got := eval[string](b, lit); got != " | 0" {
		t.Errorf("leaving the steps leaves %q lit", got)
	}
	// The button (keyboard too): pinned, the established node selected and detailed.
	// Headless, the page has no focus, so focus events need emulating.
	b.run(emulation.SetFocusEmulationEnabled(true))
	b.run(chromedp.Evaluate(`(`+li+`).querySelector('.step-loc').id = 'loc-test'`, nil), chromedp.Focus(`#loc-test`, chromedp.ByQuery))
	if got := eval[string](b, lit); got != want {
		t.Errorf("focusing the button lights %q, want %q", got, want)
	}
	b.run(chromedp.Evaluate(`(`+li+`).querySelector('.step-loc').click()`, nil))
	b.run(chromedp.Evaluate(`document.activeElement.blur()`, nil))
	got := eval[string](b, `(() => { const c = `+cy+`, l = `+li+`; return [l.classList.contains('pinned'), c.nodes(':selected').map((n) => n.id()).join(' ') === l.dataset.nodes.split(' ')[0],
		(document.querySelector('#node-detail-title')?.textContent || '').includes('folder:root')].join(' | '); })()`)
	if got != "true | true | true" {
		t.Errorf("pinning: %q (pinned | top node selected | detail)", got)
	}
	// The button is a toggle: pressed while its step is pinned, and only it.
	const pressed = `document.querySelectorAll('.facts .step-loc[aria-pressed="true"]')`
	if got := eval[string](b, `[(`+li+`).querySelector('.step-loc').getAttribute('aria-pressed'), `+pressed+`.length].join(' ')`); got != "true 1" {
		t.Errorf("pinned button (aria-pressed, pressed count): %q", got)
	}
	if got := eval[string](b, lit); got != want {
		t.Errorf("pinned step lights %q, want %q", got, want)
	}
	// Selecting the user's node marks the first step; the background clears it all.
	b.run(chromedp.Evaluate(`(() => { const c = `+cy+`; c.nodes('[kind = "subject"]')[0].emit('tap'); })()`, nil))
	if got := eval[string](b, `[...document.querySelectorAll('.facts ol.steps[data-reading="up"] > li.step.covers > .ft')].map((e) => e.textContent).join(' / ')`); got != "user:eng-002 has member on group:eng" {
		t.Errorf("the user's node covers %q", got)
	}
	b.run(chromedp.Evaluate(`(() => { const c = `+cy+`; c.emit('tap'); })()`, nil))
	if got := eval[string](b, lit+` + ' | ' + document.querySelectorAll('.facts li.step.pinned, .facts li.step.covers').length`); got != " | 0 | 0" {
		t.Errorf("tapping the background leaves %q", got)
	}
	if n := eval[int](b, pressed+`.length`); n != 0 {
		t.Errorf("%d step buttons still pressed after letting go", n)
	}
	b.checkClean("step graph")
}

// TestBrowserCheckNodeToStep: the graph leads back to the explanation.
// Tapping a node brings the step that establishes it into view in the Why
// pane (in the reading shown), and choosing a text trace line marks the
// steps covering its node, as a tap does.
func TestBrowserCheckNodeToStep(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	b.run(emulation.SetDeviceMetricsOverride(1280, 720, 1, false))
	b.open(`~/check?user=user:eng-002&relation=can_view&object=document:doc-0007&context=` +
		`%7B%22current_time%22%3A%222026-11-24T12%3A00%3A00Z%22%2C%22user_ip%22%3A%2210.1.2.3%22%7D`)
	b.waitFor("graph", `document.querySelector('#trace-canvas')?._cyreg?.cy?.nodes().length > 0 && document.querySelector('.facts li.step')`)
	b.settled()
	b.run(chromedp.Evaluate(`document.querySelector('.player [data-act="final"]').click()`, nil))
	const cy = `document.querySelector('#trace-canvas')._cyreg.cy`
	const first = `document.querySelector('.facts ol.steps[data-reading="up"] > li.step')`
	// In view: within the Why pane's visible box.
	const inView = `((el) => { const p = document.querySelector('#rpanel-why').getBoundingClientRect(), r = el.getBoundingClientRect(); return r.top >= p.top - 1 && r.bottom <= p.bottom + 1; })`
	b.run(chromedp.Evaluate(`document.querySelector('#rpanel-why').scrollTop = 1e6`, nil))
	if eval[bool](b, inView+`(`+first+`)`) {
		t.Fatal("the Why pane is too short to scroll the first step out of view; use a smaller screen")
	}
	// The user's node is established by the first step.
	b.run(chromedp.Evaluate(`void `+cy+`.nodes('[kind = "subject"]')[0].emit('tap')`, nil))
	b.waitFor("first step in view", first+`.classList.contains('covers') && `+inView+`(`+first+`)`)
	// A text trace line selects its node: the covering steps are marked.
	b.run(chromedp.Evaluate(`void `+cy+`.emit('tap')`, nil), chromedp.Click(`#rtab-trace`, chromedp.ByQuery))
	b.run(chromedp.Evaluate(`(() => { const id = `+cy+`.nodes('[kind = "subject"]')[0].id(); document.querySelector('#rpanel-trace .tl[data-node="' + id + '"]').click(); })()`, nil))
	if !eval[bool](b, first+`.classList.contains('covers')`) {
		t.Error("choosing the user's text trace line did not mark the step covering it")
	}
	b.checkClean("node to step")
}

// TestBrowserCheckWhyLead: the verdict is the answer alone (the question is
// in the summary above it); why, in one sentence, leads the Why tab, for
// allowed and denied results alike, and Copy takes it.
func TestBrowserCheckWhyLead(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	const ctx = `&context=%7B%22current_time%22%3A%222026-11-24T12%3A00%3A00Z%22%2C%22user_ip%22%3A%2210.1.2.3%22%7D`
	for _, c := range []struct{ q, lead string }{
		{`user=user:eng-002&relation=can_view&object=document:doc-0007`, `can_view needs both viewer and “member from org”. user:eng-002 has both, and “but not blocked from org” does not apply.`},
		{`user=user:mallory&relation=can_view&object=document:doc-0004`, `They are excluded by “but not blocked from org” because user:mallory has blocked on organization:acme.`},
	} {
		b.open(`~/check?` + c.q + ctx)
		b.waitFor("result", `document.querySelector('#check-result .verdict')`)
		if got := eval[string](b, `(document.querySelector('.verdict').textContent.match(/ has | does not have /) || [''])[0]`); got != "" {
			t.Errorf("%s: the verdict restates the question (%q)", c.q, got)
		}
		if got := eval[string](b, `document.querySelector('#rpanel-why > .why-lead')?.textContent || ''`); got != c.lead {
			t.Errorf("%s: why lead\n got %q\nwant %q", c.q, got, c.lead)
		}
	}
	b.checkClean("why lead")
}

// TestBrowserCheckPinSmooth: pinning a step (◎) moves the graph to its path
// in one movement (zoom and pan each change one way only, never settling and
// then jumping) and leaves the path clear of the details card.
func TestBrowserCheckPinSmooth(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	b.run(emulation.SetEmulatedMedia().WithFeatures([]*emulation.MediaFeature{{Name: "prefers-reduced-motion", Value: "no-preference"}}))
	b.open(`~/check?user=user:eng-002&relation=can_view&object=document:doc-0007&context=` +
		`%7B%22current_time%22%3A%222026-11-24T12%3A00%3A00Z%22%2C%22user_ip%22%3A%2210.1.2.3%22%7D`)
	b.waitFor("graph", `document.querySelector('#trace-canvas')?._cyreg?.cy?.nodes().length > 0 && document.querySelector('.facts li.step .step-loc')`)
	b.settled()
	const cy = `document.querySelector('#trace-canvas')._cyreg.cy`
	b.run(chromedp.Evaluate(`document.querySelector('.player [data-act="final"]').click(); window.__vp = [];
		`+cy+`.on('viewport', () => { const c = `+cy+`; __vp.push([c.zoom(), c.pan().x, c.pan().y]); });
		document.querySelectorAll('.facts ol.steps[data-reading="up"] > li.step')[3].querySelector('.step-loc').click()`, nil))
	b.run(chromedp.Sleep(700 * time.Millisecond))
	// Each of zoom, pan x and pan y moves one way only (a reversal is a bounce).
	reversals := eval[string](b, `(() => { const out = [];
		for (const k of [0, 1, 2]) { let dir = 0;
			for (let i = 1; i < __vp.length; i++) { const d = Math.sign(+(__vp[i][k] - __vp[i - 1][k]).toFixed(6)); if (!d) continue;
				if (dir && d !== dir) { out.push(['zoom', 'pan x', 'pan y'][k]); break; } dir = d; } }
		return out.join(', '); })()`)
	if reversals != "" {
		t.Errorf("pinning bounced (reversed: %s) over %d viewport changes", reversals, eval[int](b, `__vp.length`))
	}
	// The path ends clear of the details card (left of it).
	if !eval[bool](b, `(() => { const c = `+cy+`, card = document.querySelector('#node-detail').getBoundingClientRect(), box = c.container().getBoundingClientRect();
		return c.elements('.step-on').renderedBoundingBox().x2 <= card.left - box.left + 1; })()`) {
		t.Error("the pinned step's path is under the details card")
	}
	b.checkClean("pin smooth")
}

// TestBrowserCheckNestedBands: in the nested reading, each level's guide
// line has its own color (cycling, as editors color matching brackets), so
// a step's supporting steps are easy to tell apart from its neighbors'.
func TestBrowserCheckNestedBands(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	b.open(`~/check?user=user:eng-002&relation=can_view&object=document:doc-0007&context=` +
		`%7B%22current_time%22%3A%222026-11-24T12%3A00%3A00Z%22%2C%22user_ip%22%3A%2210.1.2.3%22%7D`)
	b.waitFor("steps", `document.querySelector('.facts .reading-seg [value="down"]')`)
	b.run(chromedp.Click(`.facts .reading-seg [value="down"]`, chromedp.ByQuery))
	// Each nested list: its depth, its band, and its line's color.
	got := eval[[]string](b, `[...document.querySelectorAll('.facts ul.steps-down ul.steps-down')].map((u) => {
		let d = 0; for (let p = u.parentElement; p; p = p.parentElement) if (p.matches?.('ul.steps-down')) d++;
		return d + ' ' + ([...u.classList].find((c) => c.startsWith('band')) || '') + ' ' + getComputedStyle(u).borderLeftColor; })`)
	if len(got) < 3 {
		t.Fatalf("only %d nested lists: %q", len(got), got)
	}
	colors := map[int]string{}
	for _, g := range got {
		var depth int
		var band, color string
		fmt.Sscanf(g, "%d %s", &depth, &band)
		color = g[strings.Index(g, "rgb"):]
		if want := fmt.Sprintf("band%d", (depth-1)%5+1); band != want {
			t.Errorf("a list at depth %d has %q, want %s", depth, band, want)
		}
		if c, ok := colors[depth]; ok && c != color {
			t.Errorf("two lists at depth %d have different colors: %s and %s", depth, c, color)
		}
		colors[depth] = color
	}
	for d := range colors {
		if c, ok := colors[d+1]; ok && c == colors[d] {
			t.Errorf("depths %d and %d share a color (%s)", d, d+1, c)
		}
	}
	b.checkClean("nested bands")
}

// TestBrowserChoice: a choice group (<fga-choice>, here the Why reading)
// moves focus with the arrow keys without choosing, and without stepping
// the replay as → does elsewhere; Enter on a button chooses it.
func TestBrowserChoice(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	b.open(`~/check?user=user:eng-002&relation=can_view&object=document:doc-0007`)
	b.waitFor("reading", `!!document.querySelector('fga-choice.reading-seg:defined [value="up"][aria-pressed="true"]')`)
	b.settled()
	const step = `document.querySelector('.player .step-count').textContent`
	before := eval[string](b, step)
	b.run(chromedp.Focus(`.reading-seg [value="up"]`, chromedp.ByQuery), chromedp.KeyEvent(kb.ArrowRight))
	if got := eval[string](b, `document.activeElement.value + ' ' + document.querySelector('.reading-seg').value`); got != "down up" {
		t.Errorf("after → (focused, chosen) = %q, want \"down up\"", got)
	}
	if got := eval[string](b, step); got != before {
		t.Errorf("→ in the choice stepped the replay (%q → %q)", before, got)
	}
	b.run(chromedp.KeyEvent(kb.End), chromedp.KeyEvent(kb.Enter))
	b.waitFor("flat reading", `document.querySelector('.reading-seg').value === 'flat' && !document.querySelector('.facts [data-reading="flat"]').hidden`)
	b.checkClean("choice")
}
