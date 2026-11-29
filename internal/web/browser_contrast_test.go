// Browser tests of contrast as drawn: the graphs' de-emphasis, the Why
// steps' highlights, and labels on filled colors (measured with
// contrastJS, browser_util_test.go).

package web

import (
	"fmt"
	"testing"

	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/chromedp"
)

// graphContrastJS measures what the trace graph actually draws: each
// element's computed color, composited with its opacities onto the panel,
// as a WCAG contrast ratio. It returns the worst label and line ratios for
// skipped and dimmed (off-path) elements.
const graphContrastJS = `(() => {` + contrastJS + `
  const cy = document.querySelector('#trace-canvas')._cyreg.cy;
  const panel = rgb(getComputedStyle(document.documentElement).getPropertyValue('--panel').trim());
  // fg drawn at opacity a over the panel, against the panel.
  const onPanel = (fg, a) => ratio(fg.map((v, i) => v * a + panel[i] * (1 - a)), panel);
  const worst = { skippedLabel: 99, skippedBorder: 99, dimLabel: 99, dimLine: 99, dimBorder: 99, stepDimLabel: 99, stepDimLine: 99, stepDimBorder: 99 };
  const take = (k, v) => { worst[k] = Math.min(worst[k], v); };
  cy.nodes(':visible').forEach((n) => {
    const op = n.effectiveOpacity();
    const label = onPanel(rgb(n.style('color')), op * +n.style('text-opacity'));
    if (n.hasClass('skipped')) {
      take('skippedLabel', label);
      take('skippedBorder', onPanel(rgb(n.style('border-color')), op * +n.style('border-opacity')));
    }
    const border = onPanel(rgb(n.style('border-color')), op * +n.style('border-opacity'));
    if (n.hasClass('dim')) { take('dimLabel', label); take('dimBorder', border); }
    if (n.hasClass('step-dim')) { take('stepDimLabel', label); take('stepDimBorder', border); }
  });
  cy.edges(':visible').forEach((e) => {
    if (e.hasClass('dim')) take('dimLine', onPanel(rgb(e.style('line-color')), e.effectiveOpacity()));
    if (e.hasClass('step-dim')) take('stepDimLine', onPanel(rgb(e.style('line-color')), e.effectiveOpacity()));
  });
  return worst;
})()`

// TestBrowserGraphContrast: de-emphasized parts of the trace graph (skipped
// branches, and everything off the granting path while it is highlighted)
// stay legible in both themes: labels at 4.5:1, lines and borders at 3:1.
func TestBrowserGraphContrast(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	for _, scheme := range []string{"light", "dark"} {
		t.Run(scheme, func(t *testing.T) {
			b.t = t
			b.run(emulation.SetEmulatedMedia().WithFeatures([]*emulation.MediaFeature{
				{Name: "prefers-color-scheme", Value: scheme}, {Name: "prefers-reduced-motion", Value: "reduce"}}))
			b.open(`~/check?user=user:eng-002&relation=can_view&object=document:doc-0007&context=` +
				`%7B%22current_time%22%3A%222026-11-24T12%3A00%3A00Z%22%2C%22user_ip%22%3A%2210.1.2.3%22%7D`)
			b.waitFor("highlighted path", `document.querySelector('#trace-canvas')?._cyreg?.cy?.edges('.flow').length > 0`)
			// Expand folds so every skipped and dimmed element is measured.
			b.run(chromedp.Evaluate(`(() => { const cy = document.querySelector('#trace-canvas')._cyreg.cy; cy.nodes('.fold').forEach((f) => f.emit('tap')); })()`, nil))
			got := eval[map[string]float64](b, graphContrastJS)
			for k, min := range map[string]float64{"skippedLabel": 4.5, "skippedBorder": 3, "dimLabel": 4.5, "dimLine": 3, "dimBorder": 3} {
				if got[k] == 99 {
					t.Errorf("%s: no elements measured", k)
				} else if got[k] < min {
					t.Errorf("%s contrast %.2f:1, want at least %.1f:1", k, got[k], min)
				}
			}
			t.Logf("%s: %v", scheme, got)
			b.checkClean(scheme)
		})
	}
}

// stepContrastJS measures the Why steps' highlights as painted: the text
// color and the step's background composited onto the reading pane (a 1×1
// canvas does the compositing), as WCAG contrast ratios.
const stepContrastJS = `(() => {` + contrastJS + `
  const c = document.createElement('canvas'); c.width = c.height = 1;
  const x = c.getContext('2d', { willReadFrequently: true });
  const px = (layers) => { x.clearRect(0, 0, 1, 1); for (const l of layers) { x.fillStyle = '#000'; x.fillStyle = l; x.fillRect(0, 0, 1, 1); }
    const d = x.getImageData(0, 0, 1, 1).data; return [d[0], d[1], d[2]]; };
  const panel = getComputedStyle(document.querySelector('#inspector')).backgroundColor;
  const out = {};
  for (const cls of ['pointed', 'covers', 'pinned']) {
    const ft = document.querySelector('.facts li.step.' + cls + ' > .ft');
    if (!ft) continue;
    const s = getComputedStyle(ft);
    const bg = px([panel, s.backgroundColor]);
    // A highlight that painted nothing would pass for the wrong reason.
    out[cls + 'Tinted'] = bg.join() !== px([panel]).join();
    out[cls] = ratio(px([panel, s.color]), bg);
  }
  return out;
})()`

// TestBrowserStepHighlightContrast: the Why steps' highlights (pointed at,
// covering the selected node, pinned) keep their text at 4.5:1 in both
// themes, and while a step is lit the rest of the graph stays legible
// (labels at 4.5:1, lines at 3:1).
func TestBrowserStepHighlightContrast(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	for _, scheme := range []string{"light", "dark"} {
		t.Run(scheme, func(t *testing.T) {
			b.t = t
			b.run(emulation.SetEmulatedMedia().WithFeatures([]*emulation.MediaFeature{
				{Name: "prefers-color-scheme", Value: scheme}, {Name: "prefers-reduced-motion", Value: "reduce"}}))
			b.open(`~/check?user=user:eng-002&relation=can_view&object=document:doc-0007&context=` +
				`%7B%22current_time%22%3A%222026-11-24T12%3A00%3A00Z%22%2C%22user_ip%22%3A%2210.1.2.3%22%7D`)
			b.waitFor("graph", `document.querySelector('#trace-canvas')?._cyreg?.cy?.nodes().length > 0 && document.querySelector('.facts li.step .step-loc')`)
			b.settled()
			// Pin the second step (its path lights, the rest is step-dim), and
			// mark two others as pointed at and covering.
			b.run(chromedp.Evaluate(`(() => { const ls = document.querySelectorAll('.facts ol.steps[data-reading="up"] > li.step');
				ls[1].querySelector('.step-loc').click(); ls[0].classList.add('pointed'); ls[2].classList.add('covers'); })()`, nil))
			got := eval[map[string]any](b, stepContrastJS)
			for _, cls := range []string{"pointed", "covers", "pinned"} {
				if got[cls+"Tinted"] != true {
					t.Errorf("%s step: no highlight painted (%v)", cls, got)
					continue
				}
				if r, _ := got[cls].(float64); r < 4.5 {
					t.Errorf("%s step text contrast %.2f:1, want at least 4.5:1", cls, r)
				}
			}
			g := eval[map[string]float64](b, graphContrastJS)
			for k, min := range map[string]float64{"stepDimLabel": 4.5, "stepDimLine": 3, "stepDimBorder": 3, "skippedBorder": 3} {
				if g[k] == 99 {
					t.Errorf("%s: no elements measured", k)
				} else if g[k] < min {
					t.Errorf("%s contrast %.2f:1, want at least %.1f:1", k, g[k], min)
				}
			}
			t.Logf("%s: steps %v; graph %v", scheme, got, g)
			b.checkClean(scheme)
		})
	}
}

// fillContrastJS returns the contrast of a label on its fill: a graph node
// (canvas + Cytoscape selector) or a page element (CSS selector alone).
func fillContrastJS(canvas, sel string) string {
	return fmt.Sprintf(`((canvas, sel) => {`+contrastJS+`
  let fg, bg;
  if (canvas) {
    const n = document.querySelector(canvas)?._cyreg?.cy?.nodes(sel)[0];
    if (!n) return 0;
    fg = n.style('color'); bg = n.style('background-color');
  } else {
    const el = document.querySelector(sel);
    if (!el) return 0;
    const s = getComputedStyle(el); fg = s.color; bg = s.backgroundColor;
  }
  return ratio(rgb(fg), rgb(bg));
})(%q, %q)`, canvas, sel)
}

// TestBrowserFillContrast: labels on a filled color (--on-fill) stay legible
// (4.5:1) in both themes: the open instance in the instance graph, the
// selected type in the type graph, the check's subject node, primary
// buttons, and selected type chips. White labels once fell to 1.7:1 on the
// dark theme's light colors.
func TestBrowserFillContrast(t *testing.T) {
	x := newTestExplorer(t)
	b := newBrowser(t, x)
	measure := func(what, canvas, sel string) {
		b.t.Helper()
		if canvas != "" {
			b.waitFor(what, fmt.Sprintf(`document.querySelector(%q)?._cyreg?.cy?.nodes(%q).length > 0`, canvas, sel))
		}
		if c := eval[float64](b, fillContrastJS(canvas, sel)); c < 4.5 {
			b.t.Errorf("%s: label contrast %.2f:1, want at least 4.5:1", what, c)
		}
	}
	for _, scheme := range []string{"light", "dark"} {
		t.Run(scheme, func(t *testing.T) {
			b.t = t
			b.run(emulation.SetEmulatedMedia().WithFeatures([]*emulation.MediaFeature{
				{Name: "prefers-color-scheme", Value: scheme}, {Name: "prefers-reduced-motion", Value: "reduce"}}))
			for _, obj := range []string{"group&id=eng", "document&id=doc-0007", "folder&id=eng"} {
				b.open("~/explore?type=" + obj)
				measure(obj+" open instance", "#instance-canvas", ".current")
			}
			b.open("~/explore?type=folder")
			measure("selected type", "#schema-canvas", ".sel")
			b.waitFor("type chip", `!!document.querySelector('.type-chip[data-type="folder"]')`)
			b.run(chromedp.Evaluate(`document.querySelector('.type-chip[data-type="folder"]').setAttribute('aria-pressed', 'true')`, nil))
			measure("selected type chip", "", `.type-chip[aria-pressed="true"]`)
			b.open(`~/check?user=user:eng-002&relation=can_view&object=document:doc-0007`)
			measure("subject node", "#trace-canvas", ".subject")
			measure("primary button", "", `#explain-btn`)
			b.checkClean(scheme)
		})
	}
}
