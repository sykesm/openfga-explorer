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
	openfgav1 "github.com/openfga/api/proto/openfga/v1"
	"github.com/sykesm/openfga-explorer/internal/fgatest"
)

func TestBrowserCheck(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	b.open(`~/check?user=user:eng-002&relation=can_view&object=document:doc-0007&context=` +
		`%7B%22current_time%22%3A%222026-11-24T12%3A00%3A00Z%22%2C%22user_ip%22%3A%2210.1.2.3%22%7D`)
	b.waitFor("result", `document.querySelector('#check-result .verdict.v-allowed')`)
	b.waitFor("graph", `document.querySelector('#trace-canvas')?._cyreg?.cy?.nodes().length > 0`)
	if !strings.HasPrefix(eval[string](b, `document.querySelector('.player .step-count').textContent`), "step ") ||
		eval[bool](b, `document.querySelector('.trace-text .tree').classList.contains('animating')`) {
		t.Error("with reduced motion the result should not replay")
	}

	// The form collapses to the server's summary.
	b.waitFor("collapsed form", `document.querySelector('#check-form').classList.contains('collapsed')`)
	if got := eval[string](b, `document.querySelector('.qs-text').textContent`); got != "user:eng-002 → can_view → document:doc-0007 · with context" {
		t.Errorf("summary = %q", got)
	}
	// The granting path (from the server) is highlighted; failed branches are folded.
	if n := eval[int](b, `document.querySelector('#trace-canvas')._cyreg.cy.edges('.flowpath.flow').length`); n == 0 {
		t.Error("granting path not highlighted")
	}
	// The longest granting route is laid out as a straight vertical spine.
	if n := eval[int](b, `(() => { const cy = document.querySelector('#trace-canvas')._cyreg.cy;
		const x = cy.nodes('.root').position('x');
		return cy.nodes('.flowpath:visible').filter((n) => Math.abs(n.position('x') - x) < 1).length; })()`); n < 10 {
		t.Errorf("only %d granting-path nodes on the spine", n)
	}
	// Node details come from the server, including skipped branches' verdicts.
	detail := eval[string](b, `(() => { const cy = document.querySelector('#trace-canvas')._cyreg.cy;
		const n = cy.nodes('.skipped.hint-denied')[0]; if (!n) return 'no hinted node'; n.emit('tap');
		return document.querySelector('#node-detail').innerText; })()`)
	for _, want := range []string{"this branch does not hold", "does not hold", "Explore object"} {
		if !strings.Contains(detail, want) {
			t.Errorf("skipped node detail missing %q:\n%s", want, detail)
		}
	}
	if eval[string](b, `document.querySelector('.player-status').textContent`) == "" {
		t.Error("no closing status")
	}

	// Each control sits with what it affects: the stats in the verdict, the
	// walk order over the graph, and "Add to scenario" with its option in the
	// verdict's Save popover.
	if !eval[bool](b, `!!document.querySelector('.verdict .vtop .stats') && !!document.querySelector('#trace-graph .walkbar .order-seg')`) {
		t.Error("stats should be in the verdict and the walk order over the graph")
	}
	if !eval[bool](b, `!!document.querySelector('.verdict .save-menu .capture [data-act="capture"]') && !!document.querySelector('.verdict .save-menu .capture [data-act="capture-mask"]')`) {
		t.Error("the scenario option is not grouped with its button in the Save popover")
	}
	// The order switch shows the current order; choosing it again does nothing.
	const pressed = `document.querySelector('.order-seg [aria-pressed="true"]')?.dataset.order`
	if got := eval[string](b, pressed); got != "guided" {
		t.Errorf("order switch shows %q, want guided", got)
	}
	b.run(chromedp.Evaluate(`document.querySelector('.verdict').dataset.stale = '1'`, nil),
		chromedp.Click(`.order-seg [data-order="guided"]`, chromedp.ByQuery), chromedp.Sleep(300*time.Millisecond))
	if eval[string](b, `document.querySelector('.verdict').dataset.stale || ''`) != "1" {
		t.Error("choosing the current order re-ran the check")
	}
	// Model order re-runs in the other evaluation order.
	b.run(chromedp.Click(`.order-seg [data-order="model"]`, chromedp.ByQuery))
	b.waitFor("model order", `document.querySelector('.order-note')?.textContent.includes('order the model lists')`)
	if got := eval[string](b, pressed); got != "model" {
		t.Errorf("order switch shows %q, want model", got)
	}
	if !strings.Contains(eval[string](b, `location.search`), "order=model") {
		t.Error("URL does not record the order")
	}

	// The help dialog: focus moves in, is trapped, and returns on Escape.
	b.run(chromedp.Evaluate(`document.activeElement.blur()`, nil))
	b.run(chromedp.KeyEvent("?"))
	b.waitFor("help", `!document.querySelector('.help-overlay').hidden`)
	if !eval[bool](b, `document.activeElement?.dataset.act === 'help-close'`) {
		t.Error("help dialog did not take focus")
	}
	b.run(chromedp.KeyEvent(kb.Tab))
	if !eval[bool](b, `!!document.activeElement?.closest('.help-card')`) {
		t.Error("focus left the modal dialog")
	}
	b.run(chromedp.KeyEvent(kb.Escape))
	b.waitFor("help closed", `document.querySelector('.help-overlay').hidden`)

	// Keyboard: "e" reopens the form for editing.
	b.run(chromedp.Evaluate(`document.activeElement.blur()`, nil), chromedp.KeyEvent("e"))
	b.waitFor("form expanded", `!document.querySelector('#check-form').classList.contains('collapsed')`)
	b.checkClean("check")
}

// TestBrowserInspector covers the check view's reading pane and details:
// the Why / Text trace / Who else? tabs, the details card over the graph,
// collapsing the pane, and phones (the pane above the graph).
func TestBrowserInspector(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	b.open(`~/check?user=user:eng-002&relation=can_view&object=document:doc-0007&context=` +
		`%7B%22current_time%22%3A%222026-11-24T12%3A00%3A00Z%22%2C%22user_ip%22%3A%2210.1.2.3%22%7D`)
	b.waitFor("graph", `document.querySelector('#trace-canvas')?._cyreg?.cy?.nodes().length > 0`)
	b.settled()
	// The pane starts on Why, beside the graph (left of it).
	if got := eval[string](b, `[document.querySelector('#inspector [role="tab"][aria-selected="true"]')?.dataset.tab,
		document.querySelector('#inspector').getBoundingClientRect().right <= document.querySelector('#trace-graph').getBoundingClientRect().left + 1].join(' ')`); got != "why true" {
		t.Errorf("reading pane: %q (tab, left of the graph)", got)
	}
	const card = `getComputedStyle(document.querySelector('#node-detail')).display !== 'none'`
	if !eval[bool](b, `!!document.querySelector('#trace-graph #node-detail .nd-empty') && !(`+card+`)`) {
		t.Error("details should start empty and hidden, as a card over the graph")
	}

	// Selecting a node shows the card; Escape clears and hides it.
	b.run(chromedp.Evaluate(`void document.querySelector('#trace-canvas')._cyreg.cy.nodes('.root').emit('tap')`, nil))
	b.waitFor("details", `document.querySelector('#node-detail h3')?.textContent.includes('document:doc-0007') && `+card)
	b.run(chromedp.Evaluate(`document.activeElement.blur()`, nil), chromedp.KeyEvent(kb.Escape))
	b.waitFor("cleared", `document.querySelector('#node-detail .nd-empty') && !(`+card+`)`)

	// Who else? lists holders; tracing one re-lists in the same tab.
	b.run(chromedp.Click(`#rtab-others`, chromedp.ByQuery))
	b.waitFor("others tab", `!document.querySelector('#rpanel-others').hidden && document.querySelector('#rpanel-trace').hidden`)
	b.run(chromedp.Click(`#rpanel-others form.whohas button[type="submit"]`, chromedp.ByQuery))
	b.waitFor("holders", `document.querySelector('#rpanel-others .lu-trace:not(.current)')`)
	b.run(chromedp.Click(`#rpanel-others .lu-trace:not(.current)`, chromedp.ByQuery))
	b.waitFor("re-traced", `!document.querySelector('.verdict')?.dataset.summary.startsWith('user:eng-002')`)
	// The user picker shows the traced user.
	if got := eval[string](b, `(() => { const p = document.querySelector('#check-form fga-picker[data-field="user"]'); return p.querySelector('.picker-value').value + ' ' + p.querySelector('.picker-type').value + ' ' + p.querySelector('.picker-q').value; })()`); !strings.HasPrefix(got, "user:") || strings.HasPrefix(got, "user:eng-002 ") || !strings.Contains(got, " user ") {
		t.Errorf("user picker after tracing a listed user: %q", got)
	}
	b.waitFor("re-listed", `!document.querySelector('#rpanel-others').hidden && document.querySelector('#rpanel-others .lu-trace')`)

	// Collapsing gives the graph the width; selecting a node leaves it closed
	// (details are on the graph); the rail reopens it.
	width := `document.querySelector('#trace-canvas').getBoundingClientRect().width`
	before := eval[float64](b, width)
	b.run(chromedp.Evaluate(`document.activeElement.blur()`, nil), chromedp.KeyEvent("t"))
	b.waitFor("collapsed", `document.querySelector('.trace-views').hasAttribute('collapsed')`)
	if after := eval[float64](b, width); after <= before {
		t.Errorf("graph width %.0f → %.0f after collapsing", before, after)
	}
	if !eval[bool](b, `getComputedStyle(document.querySelector('.panel-rail')).display !== 'none' && document.querySelector('.panel-rail').getAttribute('aria-expanded') === 'false'`) {
		t.Error("collapsed panel should leave a rail to reopen it")
	}
	b.run(chromedp.Evaluate(`void document.querySelector('#trace-canvas')._cyreg.cy.nodes('.root').emit('tap')`, nil))
	if !eval[bool](b, `document.querySelector('.trace-views').hasAttribute('collapsed')`) {
		t.Error("selecting a node reopened the reading pane")
	}
	b.run(chromedp.Click(`.panel-rail`, chromedp.ByQuery))
	b.waitFor("reopened", `!document.querySelector('.trace-views').hasAttribute('collapsed')`)

	// Phones: a switch shows the pane or the graph (TestBrowserCheckPhone);
	// the pane is part of the page, not floating over it.
	b.run(emulation.SetDeviceMetricsOverride(390, 844, 2, true))
	b.waitFor("switch", `getComputedStyle(document.querySelector('.view-switch')).display !== 'none'`)
	if pos := eval[string](b, `getComputedStyle(document.querySelector('.inspector')).position`); pos == "fixed" {
		t.Error("the reading pane should not float over the page on phones")
	}
	b.run(emulation.ClearDeviceMetricsOverride())
	b.checkClean("inspector")
}

// TestBrowserCheckKeepsView: leaving the Check page (for Model) and coming
// back re-runs the check; the zoom, pan, opened folds, and selected node the
// person had are put back rather than refitting the graph.
func TestBrowserCheckKeepsView(t *testing.T) {
	x, check := foldedCheck(t)
	b := newBrowser(t, x)
	b.open(check)
	b.waitFor("graph", `document.querySelector('#trace-canvas')?._cyreg?.cy?.nodes().length > 0`)
	b.settled()
	const cy = `document.querySelector('#trace-canvas')._cyreg.cy`
	// Open a fold, select a node, then zoom and pan.
	fold := eval[string](b, `(() => { const f = `+cy+`.nodes('.fold')[0]; if (!f) return ''; const id = f.id(); f.emit('tap'); return id; })()`)
	if fold == "" {
		t.Fatal("no folded branch to open")
	}
	sel := eval[string](b, `(() => { const n = `+cy+`.nodes(':visible').not('.fold').filter((n) => !!document.querySelector('.node-cards > template[data-node="' + n.id() + '"]'))[1]; n.emit('tap'); n.select(); return n.id(); })()`)
	b.run(chromedp.Evaluate(`void `+cy+`.viewport({ zoom: 1.7, pan: { x: 123, y: 45 } })`, nil))
	b.waitFor("view saved", `(JSON.parse(Object.entries(sessionStorage).find(([k]) => k.startsWith('fgax.checkView:'))?.[1] || '{}').zoom === 1.7)`)

	b.open("~/model")
	b.open("~/check")
	b.waitFor("restored graph", `document.querySelector('#trace-canvas')?._cyreg?.cy?.nodes().length > 0`)
	b.settled()
	b.waitFor("view restored", `Math.abs(`+cy+`.zoom() - 1.7) < 0.001`)
	if got := eval[[]float64](b, `[`+cy+`.pan().x, `+cy+`.pan().y]`); len(got) != 2 || got[0] != 123 || got[1] != 45 {
		t.Errorf("pan = %v, want [123 45]", got)
	}
	if eval[bool](b, cy+`.getElementById('`+fold+`').nonempty()`) {
		t.Error("the opened fold is closed again")
	}
	if !eval[bool](b, cy+`.getElementById('`+sel+`').selected()`) || !eval[bool](b, `!document.querySelector('#node-detail .nd-empty')`) {
		t.Error("the selected node and its details were not restored")
	}
	b.checkClean("check keeps view")
}

// foldedCheck is a store whose check graph has a folded branch: a union of
// six relations, none of which holds (FoldMin is 5 failed siblings), each
// with a nested failure to step into.
func foldedCheck(t *testing.T) (*testExplorer, string) {
	t.Helper()
	srv := fgatest.Start(t)
	model := "model\n  schema 1.1\ntype user\ntype group\n  relations\n    define member: [user]\ntype doc\n  relations\n"
	var rels []string
	var tuples []*openfgav1.TupleKey
	for i := 1; i <= 6; i++ {
		model += fmt.Sprintf("    define r%d: [user, group#member]\n", i)
		rels = append(rels, fmt.Sprintf("r%d", i))
		tuples = append(tuples, &openfgav1.TupleKey{User: fmt.Sprintf("group:g%d#member", i), Relation: fmt.Sprintf("r%d", i), Object: "doc:d"})
	}
	model += "    define viewer: " + strings.Join(rels, " or ") + "\n"
	st, err := srv.CreateStore(t.Context(), "folded", model, tuples)
	if err != nil {
		t.Fatal(err)
	}
	return explorerFor(t, st), "~/check?user=user:anne&relation=viewer&object=doc:d&order=all"
}

// TestBrowserCheckFillsWindow: on a large screen the graph and side panel
// are as tall as the window (filling it once scrolled to), and
// resizing the window (or the side panel) keeps a zoom the person set.
func TestBrowserCheckFillsWindow(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	b.run(emulation.SetDeviceMetricsOverride(2560, 1400, 1, false))
	b.open(`~/check?user=user:eng-002&relation=can_view&object=document:doc-0007&context=` +
		`%7B%22current_time%22%3A%222026-11-24T12%3A00%3A00Z%22%2C%22user_ip%22%3A%2210.1.2.3%22%7D`)
	b.waitFor("graph", `document.querySelector('#trace-canvas')?._cyreg?.cy?.nodes().length > 0`)
	b.waitFor("collapsed form", `document.querySelector('#check-form').classList.contains('collapsed')`)
	// As tall as the window (less a margin), so scrolled to it fills the window.
	const fills = `Math.abs(document.querySelector('#trace-graph').getBoundingClientRect().height - (innerHeight - 24)) <= 2`
	b.waitFor("graph as tall as the window", fills)
	if d := eval[float64](b, `Math.abs(document.querySelector('#trace-graph').getBoundingClientRect().bottom - document.querySelector('#inspector').getBoundingClientRect().bottom)`); d > 2 {
		t.Errorf("side panel and graph end %vpx apart", d)
	}
	const cy = `document.querySelector('#trace-canvas')._cyreg.cy`
	// The graph itself follows its box (it settles just after drawing).
	b.waitFor("graph filling its box", cy+`.height() > 900 && `+cy+`.height() === document.querySelector('#trace-canvas').clientHeight`)
	// It all fits here: no note that part of it is out of view.
	b.run(chromedp.Sleep(300 * time.Millisecond))
	if !eval[bool](b, `document.querySelector('.graph-note').hidden`) {
		t.Error("the out-of-view note shows while the whole graph is in view")
	}
	// Take charge of the view, then resize the window and toggle the panel.
	b.run(chromedp.Click(`.player [data-act="step"]`, chromedp.ByQuery), chromedp.Evaluate(`void `+cy+`.zoom(1.7)`, nil))
	b.run(emulation.SetDeviceMetricsOverride(2000, 1100, 1, false))
	b.waitFor("graph resized", fills)
	b.run(chromedp.Click(`.insp-head [data-act="toggle-pane"]`, chromedp.ByQuery))
	b.waitFor("panel collapsed", `document.querySelector('.trace-views').hasAttribute('collapsed')`)
	if z := eval[float64](b, cy+`.zoom()`); z != 1.7 {
		t.Errorf("resizing changed the zoom to %v", z)
	}
	// Finishing the walk would frame the granting path; not over the person's view.
	b.run(chromedp.Click(`.panel-rail`, chromedp.ByQuery), chromedp.Click(`.player [data-act="final"]`, chromedp.ByQuery), chromedp.Sleep(300*time.Millisecond))
	if z := eval[float64](b, cy+`.zoom()`); z != 1.7 {
		t.Errorf("finishing the walk changed the zoom to %v", z)
	}
	b.checkClean("check fills window")
}

// TestBrowserCheckEditKeepsPickerClosed: "Edit" (and "e") re-opens the
// form without opening an instance list over it; focus starts at the form,
// and "/" still opens the picker.
func TestBrowserCheckEditKeepsPickerClosed(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	b.open(`~/check?user=user:eng-002&relation=can_view&object=document:doc-0007&context=` +
		`%7B%22current_time%22%3A%222026-11-24T12%3A00%3A00Z%22%2C%22user_ip%22%3A%2210.1.2.3%22%7D`)
	b.waitFor("collapsed form", `document.querySelector('#check-form').classList.contains('collapsed')`)
	b.settled()
	const listOpen = `[...document.querySelectorAll('#check-form .picker-results')].some((r) => r.children.length > 0 && r.offsetParent)`
	for _, how := range []string{"button", "key"} {
		if how == "button" {
			b.run(chromedp.Click(`#check-form [data-act="edit-check"]`, chromedp.ByQuery))
		} else {
			b.run(chromedp.Evaluate(`document.querySelector('#check-form').classList.add('collapsed'); document.activeElement.blur()`, nil), chromedp.KeyEvent("e"))
		}
		b.waitFor("form expanded", `!document.querySelector('#check-form').classList.contains('collapsed')`)
		b.settled()
		b.run(chromedp.Sleep(300 * time.Millisecond))
		if eval[bool](b, listOpen) {
			t.Errorf("edit (%s) opened an instance list", how)
		}
		if !eval[bool](b, `document.activeElement?.id === 'check-form'`) {
			t.Errorf("edit (%s): focus is on %s, want the form", how, eval[string](b, `document.activeElement?.outerHTML.slice(0, 80) || ''`))
		}
	}
	// "/" still opens the picker on purpose.
	b.run(chromedp.KeyEvent("/"))
	b.waitFor("picker on /", `document.activeElement?.matches('#check-form .picker-q')`)
	b.checkClean("check edit")
}

// TestBrowserCheckOptionHelp: every Check option has a "?" that shows a
// plain explanation (one at a time, toggled), linked to its control for
// screen readers, without acting on the control itself.
func TestBrowserCheckOptionHelp(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	b.open("~/check")
	b.run(chromedp.Evaluate(`document.querySelector('#check-form .more-opts').open = true`, nil))
	// Every option control is described by a help paragraph that exists.
	if bad := eval[[]string](b, `[...document.querySelectorAll('#check-form .more-opts textarea, #check-form .more-opts select, #check-form .more-opts input')]
		.filter((c) => !(c.getAttribute('aria-describedby') || '-').split(' ').every((id) => document.getElementById(id)?.textContent.trim())).map((c) => c.name)`); len(bad) > 0 {
		t.Errorf("options without help: %v", bad)
	}
	// Each option control is named by its own label (the "?" button sits
	// outside it: inside, the label named the button instead).
	if bad := eval[[]string](b, `[...document.querySelectorAll('#check-form .more-opts textarea, #check-form .more-opts select, #check-form .more-opts input')]
		.filter((c) => c.labels.length !== 1 || c.labels[0].querySelector('button') || !c.labels[0].textContent.trim()).map((c) => c.name)`); len(bad) > 0 {
		t.Errorf("options without a label of their own: %v", bad)
	}
	buttons := eval[[]string](b, `[...document.querySelectorAll('#check-form [data-act="opt-help"]')].map((q) => q.getAttribute('aria-controls'))`)
	if len(buttons) != 8 {
		t.Fatalf("%d help buttons, want 8", len(buttons))
	}
	if small := eval[int](b, `[...document.querySelectorAll('#check-form .opt-q')].filter((q) => { const r = q.getBoundingClientRect(); return r.width < 24 || r.height < 24; }).length`); small > 0 {
		t.Errorf("%d help buttons are smaller than 24×24", small)
	}
	// Each option's caption (name and "?") sits above its control, not into it.
	for _, w := range []int64{1440, 1100} {
		b.run(emulation.SetDeviceMetricsOverride(w, 800, 1, false))
		if bad := eval[[]string](b, `[...document.querySelectorAll('#check-form .opts .opt')].filter((l) => {
			const cap = l.querySelector('.opt-cap').getBoundingClientRect(), c = l.querySelector('select, input').getBoundingClientRect();
			return cap.bottom > c.top + 1; }).map((l) => l.textContent.trim().split('\n')[0])`); len(bad) > 0 {
			t.Errorf("at %dpx these captions run into their controls: %v", w, bad)
		}
	}
	shown := `[...document.querySelectorAll('#check-form .opt-help')].filter((h) => !h.hidden).map((h) => h.id)`
	order := `document.querySelector('#check-form select[name="order"]')`
	before := eval[string](b, order+`.value`)
	for _, id := range buttons {
		b.run(chromedp.Click(`#check-form [aria-controls="`+id+`"]`, chromedp.ByQuery))
		if got := eval[[]string](b, shown); len(got) != 1 || got[0] != id {
			t.Errorf("after ? for %s, shown: %v", id, got)
		}
		if !eval[bool](b, `document.querySelector('#check-form [aria-controls="`+id+`"]').getAttribute('aria-expanded') === 'true'`) {
			t.Errorf("? for %s is not marked expanded", id)
		}
	}
	b.run(chromedp.Click(`#check-form [aria-controls="`+buttons[len(buttons)-1]+`"]`, chromedp.ByQuery))
	if got := eval[[]string](b, shown); len(got) != 0 {
		t.Errorf("pressing ? again left %v shown", got)
	}
	if eval[string](b, order+`.value`) != before || eval[bool](b, `document.activeElement?.name === 'order'`) {
		t.Error("pressing ? acted on the option's control")
	}
	b.checkClean("check option help")
}

// TestBrowserCheckTuplesRead: the result says how many tuples the walk read,
// and its "?" breaks the calls down and says what is not counted.
func TestBrowserCheckTuplesRead(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	b.open(`~/check?user=user:eng-002&relation=can_view&object=document:doc-0007&context=` +
		`%7B%22current_time%22%3A%222026-11-24T12%3A00%3A00Z%22%2C%22user_ip%22%3A%2210.1.2.3%22%7D`)
	b.waitFor("result", `document.querySelector('#check-result .verdict')`)
	stats := eval[string](b, `document.querySelector('.verdict .stats').textContent.replace(/\s+/g, ' ')`)
	m := regexp.MustCompile(`(\d+) tuples? read · (\d+) walk \+ \d+ verify calls`).FindStringSubmatch(stats)
	if m == nil || m[1] == "0" {
		t.Fatalf("no tuples-read count in %q", stats)
	}
	b.run(chromedp.Click(`.verdict [aria-controls="h-calls"]`, chromedp.ByQuery))
	b.waitFor("calls help", `!document.querySelector('#h-calls').hidden`)
	help := eval[string](b, `document.querySelector('#h-calls').textContent.replace(/\s+/g, ' ')`)
	for _, want := range []string{"which returned " + m[1] + " tuple", "Check call", "ListObjects call", "not counted"} {
		if !strings.Contains(help, want) {
			t.Errorf("calls help lacks %q:\n%s", want, help)
		}
	}
	if strings.Contains(stats, "cache") {
		t.Errorf("the first check mentions the cache: %q", stats)
	}
	// The kinds add up to the walk's calls.
	sum := eval[int](b, `[...document.querySelector('#h-calls').textContent.matchAll(/(\d+) (?:Read|Check|ListObjects) calls?\b/g)].slice(0, 3).reduce((s, x) => s + +x[1], 0)`)
	if fmt.Sprint(sum) != m[2] {
		t.Errorf("call kinds add up to %d, the result says %s walk calls:\n%s", sum, m[2], help)
	}

	// The same check again (within the read cache's lifetime): the reads that
	// the explorer's cache answered are counted apart from the store's.
	b.open(`~/check?user=user:eng-002&relation=can_view&object=document:doc-0007&context=` +
		`%7B%22current_time%22%3A%222026-11-24T12%3A00%3A00Z%22%2C%22user_ip%22%3A%2210.1.2.3%22%7D`)
	b.waitFor("result again", `document.querySelector('#check-result .verdict')`)
	stats = eval[string](b, `document.querySelector('.verdict .stats').textContent.replace(/\s+/g, ' ')`)
	c := regexp.MustCompile(`(\d+) tuples? read \((\d+) from the explorer's cache\)`).FindStringSubmatch(stats)
	if c == nil {
		t.Fatalf("the repeated check does not say what came from the cache: %q", stats)
	}
	total, cached := 0, 0
	fmt.Sscan(c[1], &total)
	fmt.Sscan(c[2], &cached)
	if cached == 0 || cached > total {
		t.Errorf("%d of %d tuples from the cache", cached, total)
	}
	help = eval[string](b, `document.querySelector('#h-calls').textContent.replace(/\s+/g, ' ')`)
	if want := fmt.Sprintf("%d came from the store", total-cached); !strings.Contains(help, want) || !strings.Contains(help, "30s") {
		t.Errorf("calls help lacks %q or the cache lifetime:\n%s", want, help)
	}
	b.checkClean("tuples read")
}

// Copy puts the verdict, the numbered "Why" steps (once, from the user up),
// the text trace and the permalink on the clipboard as Markdown.
func TestBrowserCopyMarkdown(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	b.open(`~/check?user=user:eng-002&relation=can_view&object=document:doc-0007&context=` +
		`%7B%22current_time%22%3A%222026-11-24T12%3A00%3A00Z%22%2C%22user_ip%22%3A%2210.1.2.3%22%7D`)
	b.waitFor("result", `document.querySelector('#check-result .facts')`)
	b.settled()
	b.run(chromedp.Evaluate(`window.__copied = null;
		Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText: (s) => { window.__copied = s; return Promise.resolve(); } } });
		document.querySelector('.player [data-act="copy-md"]').click()`, nil))
	b.waitFor("copied", `window.__copied !== null`)
	md := eval[string](b, `window.__copied`)
	steps := eval[int](b, `document.querySelectorAll('.facts ol.steps[data-reading="up"] > li.step').length`)
	for _, want := range []string{"**✓ Allowed**:", "\nWhy:\n1. user:eng-002 has member on group:eng\n", fmt.Sprintf("\n%d. ", steps), "```text\n", "document:doc-0007#can_view", "Permalink: http"} {
		if !strings.Contains(md, want) {
			t.Errorf("copied Markdown lacks %q:\n%s", want, md)
		}
	}
	if strings.Contains(md, fmt.Sprintf("\n%d. ", steps+1)) || strings.Contains(md, "undefined") {
		t.Errorf("copied Markdown repeats steps or has undefined parts:\n%s", md)
	}
	b.checkClean("copy markdown")
}

// "show N more" under a who-has list extends the same list, which then
// scrolls as one, and can be folded back.
func TestBrowserWhoHasShowMore(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	b.open("~/explore?type=group&id=eng")
	b.waitFor("instance panel", `document.querySelector('#instance-panel .instance[data-object="group:eng"]')`)
	b.settled()
	b.run(chromedp.Click(`#rel-member .whohas-d > summary`, chromedp.ByQuery))
	b.run(chromedp.Click(`#rel-member form.whohas button[type="submit"]`, chromedp.ByQuery))
	b.waitFor("holders", `document.querySelector('#rel-member .lu-list li')`)
	const lists = `document.querySelectorAll('#rel-member .lu ul').length`
	if n := eval[int](b, lists); n != 1 {
		t.Fatalf("who-has renders %d lists, want 1", n)
	}
	visible := `[...document.querySelectorAll('#rel-member .lu-list > li')].filter((li) => !li.hidden).length`
	total := eval[int](b, `document.querySelectorAll('#rel-member .lu-list > li').length`)
	if v := eval[int](b, visible); v != 20 || total <= v {
		t.Fatalf("before: %d of %d shown, want the first 20 of more", v, total)
	}
	b.run(chromedp.Click(`#rel-member [data-act="lu-more"]`, chromedp.ByQuery))
	if v := eval[int](b, visible); v != total {
		t.Errorf("after show more: %d of %d shown", v, total)
	}
	scroll := eval[string](b, `(() => { const l = document.querySelector('#rel-member .lu-list');
		return getComputedStyle(l).overflowY + ' ' + (l.scrollHeight > l.clientHeight); })()`)
	if scroll != "auto true" {
		t.Errorf("the extended list does not scroll as one: %q", scroll)
	}
	if s := eval[string](b, `document.querySelector('#rel-member [data-act="lu-more"]').getAttribute('aria-expanded')`); s != "true" {
		t.Errorf("aria-expanded = %q after show more", s)
	}
	b.run(chromedp.Click(`#rel-member [data-act="lu-more"]`, chromedp.ByQuery))
	if v := eval[int](b, visible); v != 20 {
		t.Errorf("after show fewer: %d shown", v)
	}
	b.checkClean("who has")
}

// Following a link from a result to Explore and coming back keeps the result
// as it was left: no replay, "Why" still open, the same side panel tab and
// zoom. Coming back by the Check tab restores from the tab's session; coming
// back by Back may reload the result's URL (when the browser does not keep
// the page), which counts as a return when it is the check last run.
func TestBrowserCheckReturnKeepsView(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	const check = `~/check?user=user:eng-002&relation=can_view&object=document:doc-0007&context=` +
		`%7B%22current_time%22%3A%222026-11-24T12%3A00%3A00Z%22%2C%22user_ip%22%3A%2210.1.2.3%22%7D`
	const state = `JSON.stringify({ pane: document.querySelector('#rpanel-why')?.scrollTop, step: document.querySelector('.player .step-count')?.textContent,
		play: document.querySelector('.player [data-act="play"]')?.textContent, tab: document.querySelector('#inspector [role="tab"][aria-selected="true"]')?.dataset.tab,
		zoom: document.querySelector('#trace-canvas')?._cyreg?.cy?.zoom().toFixed(2) })`
	for _, how := range []string{"reloaded URL", "Check tab"} {
		b.open(check)
		b.waitFor("result", `document.querySelector('#check-result .facts')`)
		b.waitFor("graph", `document.querySelector('#trace-canvas')?._cyreg?.cy?.nodes().length > 0`) // drawn after the result shows
		b.run(chromedp.Evaluate(`document.querySelector('.player [data-act="final"]').click(); document.querySelector('#rpanel-why').scrollTop = 90;
			document.querySelector('#trace-canvas')._cyreg.cy.zoom(1.37); void 0`, nil), chromedp.Sleep(500*time.Millisecond))
		var before, after, href string
		b.run(chromedp.Evaluate(state, &before), chromedp.Evaluate(`location.href`, &href))
		b.run(chromedp.Evaluate(`document.querySelector('.facts .fref a').click()`, nil))
		b.run(chromedp.Sleep(1500*time.Millisecond), chromedp.WaitReady(`html[data-ready="true"]`, chromedp.ByQuery))
		if how == "reloaded URL" {
			b.run(chromedp.Navigate(href))
		} else {
			b.run(chromedp.Click(`a[href$="/check"]:not([href*="?"])`, chromedp.ByQuery))
		}
		b.run(chromedp.Sleep(1000*time.Millisecond), chromedp.WaitReady(`html[data-ready="true"]`, chromedp.ByQuery))
		b.waitFor("result back", `document.querySelector('#check-result .facts') && document.querySelector('#trace-canvas')?._cyreg?.cy`)
		b.run(chromedp.Sleep(1500 * time.Millisecond))
		b.run(chromedp.Evaluate(state, &after))
		if after != before {
			t.Errorf("%s: came back to %s, left %s", how, after, before)
		}
	}
	b.checkClean("return keeps view")
}

// TestBrowserCheckPhone: on a phone the check page never scrolls sideways
// (everything wraps or scrolls inside its own box), and the graph gets
// most of the screen's height.
func TestBrowserCheckPhone(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	b.run(emulation.SetDeviceMetricsOverride(390, 844, 2, true))
	b.open(`~/check?user=user:eng-002&relation=can_view&object=document:doc-0007&context=` +
		`%7B%22current_time%22%3A%222026-11-24T12%3A00%3A00Z%22%2C%22user_ip%22%3A%2210.1.2.3%22%7D`)
	b.waitFor("graph", `document.querySelector('#trace-canvas')?._cyreg?.cy?.nodes().length > 0`)
	b.settled()
	// What sticks out past the right edge, outside boxes that scroll on their
	// own or cut short with an ellipsis (cut off by a box that hides its
	// overflow counts: it can't be read).
	const over = `(() => { const w = document.documentElement.clientWidth; const out = [];
		for (const el of document.body.querySelectorAll('*')) {
			const r = el.getBoundingClientRect();
			if (r.width === 0 || r.right <= w + 1) continue;
			let clipped = false;
			// main is the page's own scroll box: scrolling it sideways is the page scrolling.
			for (let p = el.parentElement; p && p.tagName !== 'MAIN' && p !== document.body; p = p.parentElement) {
				const s = getComputedStyle(p);
				if ((/(auto|scroll)/.test(s.overflowX) || s.textOverflow === 'ellipsis') && p.getBoundingClientRect().right <= w + 1) { clipped = true; break; }
			}
			if (!clipped) out.push(el.tagName.toLowerCase() + (el.id ? '#' + el.id : '') + (el.classList.length ? '.' + [...el.classList].join('.') : '') + ' ' + Math.round(r.right));
		}
		return out.slice(0, 12).join(', '); })()`
	if got := eval[string](b, over); got != "" {
		t.Errorf("past the right edge of a 390px screen: %s", got)
	}
	if sw := eval[int](b, `Math.max(document.scrollingElement.scrollWidth - document.documentElement.clientWidth, document.querySelector('main').scrollWidth - document.querySelector('main').clientWidth)`); sw > 0 {
		t.Errorf("the page scrolls sideways by %dpx", sw)
	}
	// The header and verdict are compact enough that the switch is on the
	// first screen; the brand keeps its name for screen readers.
	if top := eval[float64](b, `document.querySelector('.view-switch').getBoundingClientRect().top / innerHeight`); top > 0.6 {
		t.Errorf("the Explanation / Graph switch starts %.0f%% down the screen, want the top 60%%", top*100)
	}
	// The stats are short counts (the "?" help has the full account).
	if got := eval[string](b, `[document.querySelector('.vtop .stats .stat-short').offsetParent !== null, document.querySelector('.vtop .stats .stat-long').offsetParent === null, document.querySelector('.vtop .stats').getBoundingClientRect().height <= 44].join(' ')`); got != "true true true" {
		t.Errorf("phone stats (short shown | long hidden | about one line): %q", got)
	}
	if name := eval[string](b, `document.querySelector('.brand').textContent.trim()`); !strings.Contains(name, "OpenFGA Explorer") {
		t.Errorf("brand link text %q", name)
	}
	// One at a time: the explanation first; the switch shows the graph,
	// measured and drawn at its size, and is remembered.
	const shown = `[getComputedStyle(document.querySelector('#inspector')).display !== 'none', getComputedStyle(document.querySelector('#trace-graph')).display !== 'none'].join(' ')`
	if got := eval[string](b, shown); got != "true false" {
		t.Errorf("at first (pane, graph): %q, want the pane only", got)
	}
	b.run(chromedp.Click(`.view-switch [data-view="graph"]`, chromedp.ByQuery))
	if got := eval[string](b, shown); got != "false true" {
		t.Errorf("after Graph (pane, graph): %q, want the graph only", got)
	}
	const cy = `document.querySelector('#trace-canvas')._cyreg.cy`
	b.waitFor("graph measured", cy+`.width() > 300 && `+cy+`.height() > 300`)
	if h := eval[float64](b, `document.querySelector('#trace-canvas').getBoundingClientRect().height / innerHeight`); h < 0.6 {
		t.Errorf("the graph is %.0f%% of the screen's height, want at least 60%%", h*100)
	}
	if got := eval[string](b, `document.querySelector('.view-switch [aria-pressed="true"]').dataset.view + ' ' + localStorage.getItem('fgax.phoneView')`); got != "graph \"graph\"" {
		t.Errorf("pressed and remembered: %q", got)
	}
	// Pinning a step (◎) from the explanation shows it on the graph.
	b.run(chromedp.Click(`.view-switch [data-view="read"]`, chromedp.ByQuery), chromedp.Click(`#rpanel-why li.step .step-loc`, chromedp.ByQuery))
	if got := eval[string](b, shown); got != "false true" {
		t.Errorf("after pinning a step (pane, graph): %q, want the graph", got)
	}
	b.checkClean("check phone")
}

// TestBrowserMenus: the dropdowns (<fga-menu>: Context in the header, and
// Save to scenario and More on the check page) all close on Escape, which
// returns focus to their button, and on a click outside. Save and More
// once stayed open until their button was pressed again.
func TestBrowserMenus(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	b.open(`~/check?user=user:eng-002&relation=can_view&object=document:doc-0007`)
	b.waitFor("result", `document.querySelector('#check-result .verdict')`)
	b.waitFor("menus", `document.querySelectorAll('fga-menu:defined > details').length === 3`)
	open := func(sel string) bool { return eval[bool](b, `document.querySelector('`+sel+`').open`) }
	for _, sel := range []string{`.ctx-menu > details`, `details.save-menu`, `details.player-opts`} {
		b.run(chromedp.Click(sel+` > summary`, chromedp.ByQuery))
		b.waitFor(sel+" open", `document.querySelector('`+sel+`').open`)
		b.run(chromedp.KeyEvent(kb.Escape))
		if open(sel) {
			t.Errorf("%s: still open after Escape", sel)
		}
		if !eval[bool](b, `document.activeElement === document.querySelector('`+sel+` > summary')`) {
			t.Errorf("%s: Escape did not return focus to its button", sel)
		}
		b.run(chromedp.Click(sel+` > summary`, chromedp.ByQuery))
		b.waitFor(sel+" open again", `document.querySelector('`+sel+`').open`)
		b.run(chromedp.MouseClickXY(8, 300)) // the page, left of the menus
		if open(sel) {
			t.Errorf("%s: still open after a click outside", sel)
		}
	}
	// Opening the context moves focus to its text.
	b.run(chromedp.Click(`.ctx-menu summary`, chromedp.ByQuery))
	b.waitFor("context text focused", `document.activeElement === document.querySelector('.ctx-text')`)
	// One menu at a time: opening another closes it.
	b.run(chromedp.Click(`details.player-opts > summary`, chromedp.ByQuery))
	if open(`.ctx-menu > details`) {
		t.Error("the context stayed open when More opened")
	}
	b.checkClean("menus")
}

// TestBrowserSplitResize: the panes beside the graphs (<fga-split>: Check's
// reading pane on the left, Explore's side panel on the right) resize from
// the keyboard, by the side they are on, and keep their width on reload.
func TestBrowserSplitResize(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	for _, c := range []struct{ page, handle, pane, grow string }{
		{`~/check?user=user:eng-002&relation=can_view&object=document:doc-0007`, `.trace-views > .splitter`, `#inspector`, kb.ArrowRight},
		{`~/explore?type=document`, `.explore-layout > .side-resizer`, `#explore-side`, kb.ArrowLeft},
	} {
		b.open(c.page)
		b.waitFor("split", `!!document.querySelector('fga-split:defined `+c.pane+`')`)
		width := `Math.round(document.querySelector('` + c.pane + `').getBoundingClientRect().width)`
		before := eval[int](b, width)
		b.run(chromedp.Focus(c.handle, chromedp.ByQuery), chromedp.KeyEvent(c.grow), chromedp.KeyEvent(c.grow))
		after := eval[int](b, width)
		if after < before+40 {
			t.Errorf("%s: two key presses grew the pane from %d to %d px, want about +48", c.pane, before, after)
		}
		if v := eval[string](b, `document.querySelector('`+c.handle+`').getAttribute('aria-valuenow')`); v == "" {
			t.Errorf("%s: the separator has no aria-valuenow", c.handle)
		}
		b.open(c.page)
		b.waitFor("split again", `!!document.querySelector('fga-split:defined `+c.pane+`')`)
		if got := eval[int](b, width); got < after-2 || got > after+2 {
			t.Errorf("%s: after a reload the pane is %d px, want %d", c.pane, got, after)
		}
		b.checkClean(c.pane)
	}
}

// TestBrowserCheckBack: after two checks on the page, Back shows the first
// one with its graph drawn. htmx's history snapshot once put back the old
// graph's drawing surface over the redrawn graph, hiding it.
func TestBrowserCheckBack(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	b.open(`~/check`)
	run := func(object string) {
		b.run(chromedp.Evaluate(`(() => { const f = document.querySelector('#check-form');
			const set = (n, v) => { f.querySelector('[name="' + n + '"]').value = v; };
			set('user', 'user:eng-002'); set('relation', 'can_view'); set('object', '`+object+`'); htmx.trigger(f, 'submit'); })()`, nil))
		b.waitFor(object, `document.querySelector('#check-result .verdict')?.dataset.object === '`+object+`' && document.querySelector('#trace-canvas')?._cyreg?.cy?.nodes(':visible').length > 0`)
	}
	run("document:doc-0007")
	run("document:doc-0004")
	b.run(chromedp.Evaluate(`history.back()`, nil))
	// Back reloads the page: wait for the new one.
	b.run(chromedp.Sleep(500*time.Millisecond), chromedp.WaitReady(`html[data-ready="true"]`, chromedp.ByQuery))
	b.waitFor("first check again", `new URLSearchParams(location.search).get('object') === 'document:doc-0007' && document.querySelector('#check-result .verdict')?.dataset.object === 'document:doc-0007' && document.querySelector('#trace-canvas')?._cyreg?.cy?.nodes(':visible').length > 0`)
	if n := eval[int](b, `document.querySelector('#trace-canvas').children.length`); n != 1 {
		t.Errorf("the graph's box holds %d drawing surfaces, want 1 (a stale one covers the graph)", n)
	}
	b.checkClean("back")
}
