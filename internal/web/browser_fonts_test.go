package web

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/chromedp"
)

// fontVariants restyle the page's type through its tokens (app.css :root):
// other typefaces (each with fallbacks on macOS and Linux, so CI tries them
// too), every size one step up, heavier weights, and all of these at once.
// To try another typeface, add a variant here.
var fontVariants = []struct {
	name  string
	props map[string]string
	// sameSize is false for variants that enlarge the type, where a bar
	// may wrap onto a second row by design.
	sameSize bool
}{
	{"as designed", nil, true},
	{"wide sans", map[string]string{"--sans": `Verdana, "DejaVu Sans", sans-serif`}, true},
	{"narrow sans", map[string]string{"--sans": `"Arial Narrow", "Liberation Sans Narrow", "DejaVu Sans Condensed", sans-serif`}, true},
	{"wide mono", map[string]string{"--mono": `"Courier New", "Liberation Mono", "DejaVu Sans Mono", monospace`}, true},
	{"one size up", map[string]string{"--fs-xs": "12px", "--fs-sm": "13px", "--fs-md": "14px", "--fs-base": "16px", "--fs-lg": "18px", "--fs-xl": "20px", "--fs-2xl": "24px"}, false},
	{"heavier", map[string]string{"--fw-normal": "500", "--fw-strong": "700", "--fw-heavy": "800"}, true},
	{"all at once", map[string]string{
		"--sans": `Verdana, "DejaVu Sans", sans-serif`, "--mono": `"Courier New", "Liberation Mono", "DejaVu Sans Mono", monospace`,
		"--fs-xs": "12px", "--fs-sm": "13px", "--fs-md": "14px", "--fs-base": "16px", "--fs-lg": "18px", "--fs-xl": "20px", "--fs-2xl": "24px",
		"--fw-normal": "500", "--fw-strong": "700", "--fw-heavy": "800",
	}, false},
}

// fontLayoutJS lists what the page gets wrong in its current type:
// sideways scrolling, controls and labels that clip their text, controls
// in a bar that overlap or spill out of it, and (on the check page) parts
// meant to keep their size that change it with their text. oneRow also
// asks that the replay bar stays on one row.
const fontLayoutJS = `((oneRow) => {
  const issues = [];
  const shown = (e) => { const r = e.getBoundingClientRect(); return r.width > 0 && r.height > 0 && getComputedStyle(e).visibility !== 'hidden'; };
  const name = (e) => e.localName + (e.className && typeof e.className === 'string' ? '.' + e.className.trim().split(/\s+/).join('.') : '') + (e.textContent.trim() ? ' "' + e.textContent.trim().slice(0, 24) + '"' : '');
  if (document.documentElement.scrollWidth > innerWidth + 1) issues.push('the page scrolls sideways (' + document.documentElement.scrollWidth + ' > ' + innerWidth + ')');
  for (const e of document.querySelectorAll('button, .btn, .tag, .chip, .fk, .tabs a, [role="tab"]')) {
    if (shown(e) && !e.closest('[hidden], template') && e.scrollWidth > e.clientWidth + 1) issues.push('clips its text: ' + name(e));
  }
  for (const bar of document.querySelectorAll('.top, .canvas-bar, .walkbar, .player, .vtop, .insp-head, .facts-head, .qrow, .capture-row, .chooser-actions, .actions, .seg')) {
    if (!shown(bar)) continue;
    const scrolls = ['auto', 'scroll'].includes(getComputedStyle(bar).overflowX);
    const br = bar.getBoundingClientRect();
    const kids = [...bar.children].filter(shown);
    kids.forEach((a, i) => {
      const ra = a.getBoundingClientRect();
      if (!scrolls && (ra.right > br.right + 1 || ra.left < br.left - 1)) issues.push('spills out of ' + name(bar).split(' ')[0] + ': ' + name(a));
      for (const b of kids.slice(i + 1)) {
        const rb = b.getBoundingClientRect();
        const w = Math.min(ra.right, rb.right) - Math.max(ra.left, rb.left), h = Math.min(ra.bottom, rb.bottom) - Math.max(ra.top, rb.top);
        if (w > 1 && h > 1) issues.push('overlap in ' + name(bar).split(' ')[0] + ': ' + name(a) + ' and ' + name(b));
      }
    });
  }
  const play = document.querySelector('.player [data-act="play"]');
  const label = play?.querySelector('.play-label');
  if (play && label && shown(play)) {
    const was = label.textContent, widths = new Set();
    for (const t of ['▶ Replay walk', '❚❚ Pause', '▶ Resume']) { label.textContent = t; widths.add(play.getBoundingClientRect().width.toFixed(1)); }
    label.textContent = was;
    if (widths.size > 1) issues.push('the play button changes width with its label: ' + [...widths].join(', '));
  }
  const count = document.querySelector('.player .step-count');
  if (count && shown(count)) {
    const was = count.textContent, widths = new Set();
    for (const t of ['step 1 / 18', 'step 18 / 18', 'step 999 / 999']) { count.textContent = t; widths.add(count.getBoundingClientRect().width.toFixed(1)); }
    count.textContent = was;
    if (widths.size > 1) issues.push('the step count changes width with its number: ' + [...widths].join(', '));
  }
  const player = document.querySelector('.player');
  if (oneRow && player && play && shown(player)) {
    // One row: every control's top within 8px of the play button's.
    const top = play.getBoundingClientRect().top;
    const off = [...player.children].filter(shown).filter((c) => Math.abs(c.getBoundingClientRect().top - top) >= 8);
    if (off.length) issues.push('the replay bar wraps: ' + off.map(name).join(', ') + ' on another row');
  }
  return issues;
})`

// TestBrowserLayoutAcrossFonts: the pages keep their layout in other type
// (fontVariants) at a laptop's width and a phone's (fontLayoutJS): changing
// the typeface, the sizes, or the weights must not break them.
func TestBrowserLayoutAcrossFonts(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	pages := []struct{ name, url, ready string }{
		{"Explore", "~/explore?type=document&id=doc-0007", `document.querySelector('#instance-panel .instance') && document.querySelector('#type-panel [data-selected-type]')`},
		{"Check", "~/check?user=user:eng-002&relation=can_view&object=document:doc-0007", `document.querySelector('#trace-canvas')?._cyreg?.cy?.nodes().length > 0`},
		{"Model", "~/model", `document.querySelector('.model-page')`},
		{"Scenarios", "~/scenarios", `document.querySelector('main h1')`},
		{"Changes", "~/changes?range=24h", `document.querySelector('#change-rows tr')`},
	}
	widths := []struct {
		name string
		w, h int64
		// laptop: the width at which the replay bar fits on one row.
		laptop bool
	}{{"laptop", 1280, 800, true}, {"phone", 390, 844, false}}
	for _, size := range widths {
		b.run(emulation.SetDeviceMetricsOverride(size.w, size.h, 1, size.w < 500))
		for _, p := range pages {
			b.open(p.url)
			b.waitFor(p.name, p.ready)
			b.settled()
			if p.name == "Check" {
				// The finished result, as most people see it.
				b.run(chromedp.Evaluate(`document.querySelector('.player [data-act="final"]').click()`, nil), chromedp.Sleep(300*time.Millisecond))
			}
			for _, v := range fontVariants {
				props, _ := json.Marshal(v.props)
				b.run(chromedp.Evaluate(fmt.Sprintf(`(() => { const s = document.documentElement.style;
					for (const k of [...s]) if (k.startsWith('--')) s.removeProperty(k);
					for (const [k, val] of Object.entries(%s || {})) s.setProperty(k, val); })()`, props), nil),
					chromedp.Sleep(150*time.Millisecond))
				issues := eval[[]string](b, fmt.Sprintf(`%s(%v)`, fontLayoutJS, size.laptop && v.sameSize))
				if len(issues) > 0 {
					t.Errorf("%s, %s, %s:\n  %s", p.name, size.name, v.name, strings.Join(issues, "\n  "))
				}
			}
		}
	}
	b.checkClean("fonts")
}
