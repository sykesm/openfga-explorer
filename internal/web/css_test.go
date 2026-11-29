package web

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"
)

// TestTypeScale: every font size in the stylesheet is one of the --fs-*
// tokens, so sizes stay on the scale rather than drifting a half pixel at
// a time.
func TestTypeScale(t *testing.T) {
	css, err := os.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	sizes := regexp.MustCompile(`font-size:\s*([^;}]+)`).FindAllSubmatch(css, -1)
	if len(sizes) == 0 {
		t.Fatal("no font sizes found")
	}
	token := regexp.MustCompile(`^var\(--fs-[a-z0-9]+\)\s*$`)
	for _, m := range sizes {
		if !token.Match(m[1]) {
			t.Errorf("font-size: %s is not a --fs-* token", m[1])
		}
	}
	if !regexp.MustCompile(`font: var\(--fs-base\)`).Match(css) {
		t.Error("the body font is not --fs-base")
	}
}

// TestLayoutSpacing: the bars across a graph, the cards, and the space
// between stacked sections use the spacing tokens, so they stay alike.
func TestLayoutSpacing(t *testing.T) {
	css, err := os.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	uses := map[string][]string{
		"--pad-bar":  {`.canvas-bar`, `.legend`, `.canvas-note`, `.walkbar`, `.player`},
		"--pad-card": {`.check-form`, `.verdict`, `.node-detail`, `.scn-summary`, `.scn-test`},
		"--stack":    {`.verdict`, `.trace-views`, `.panel + .panel`, `.scn-test`, `.scn-cols`},
	}
	for tok, sels := range uses {
		if !regexp.MustCompile(`(?m)^\s*` + tok + `:`).Match(css) {
			t.Errorf("%s is not defined", tok)
		}
		for _, sel := range sels {
			rule := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(sel) + `\s*(,[^{]*)?\{([^}]*)\}`).FindSubmatch(css)
			if rule == nil {
				t.Errorf("no rule for %s", sel)
			} else if !strings.Contains(string(rule[2]), "var("+tok+")") {
				t.Errorf("%s does not use var(%s)", sel, tok)
			}
		}
	}
}

// TestColorsFromTokens: colors are defined once per theme, in the :root
// blocks, and everything else uses the tokens. A literal white in a rule
// once looked fine in the light theme and failed contrast in the dark.
func TestColorsFromTokens(t *testing.T) {
	css, err := os.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	literal := regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b|\b(rgba?|hsla?|hwb|lab|lch|oklab|oklch)\(|:\s*(white|black)\b`)
	rules := regexp.MustCompile(`(?s):root \{.*?\n\s*\}`).ReplaceAll(css, nil)
	rules = regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAll(rules, nil)
	for line := range strings.SplitSeq(string(rules), "\n") {
		if literal.MatchString(line) {
			t.Errorf("color literal outside the :root token blocks: %s", strings.TrimSpace(line))
		}
	}
	// Graph styles read the palette from CSS (core.js pal, categoricalColor).
	js, err := filepath.Glob("static/js/*.js")
	if err != nil || len(js) == 0 {
		t.Fatal("no browser modules found", err)
	}
	quoted := regexp.MustCompile("['\"`](#[0-9a-fA-F]{3,8}|(rgba?|hsla?)\\(\\d[^'\"`]*|white|black)['\"`]")
	for _, f := range js {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(src), "\n") {
			// core.js resets a canvas fill to parse colors and blends tokens.
			if filepath.Base(f) == "core.js" && strings.Contains(line, "mixCtx.fillStyle = '#000'") {
				continue
			}
			if m := quoted.FindString(line); m != "" {
				t.Errorf("%s:%d: color literal %s; read it from a CSS token (core.js pal)", f, i+1, m)
			}
		}
	}
}

// TestStackingLayers: every z-index is a named layer (--z-*), or one above
// it, so the order of overlays is decided in one place.
func TestStackingLayers(t *testing.T) {
	css, err := os.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	zs := regexp.MustCompile(`z-index:\s*([^;}]+)`).FindAllSubmatch(css, -1)
	if len(zs) == 0 {
		t.Fatal("no z-index found")
	}
	layer := regexp.MustCompile(`^(var\(--z-[a-z-]+\)|calc\(var\(--z-[a-z-]+\) \+ 1\))\s*$`)
	for _, m := range zs {
		if !layer.Match(m[1]) {
			t.Errorf("z-index: %s is not a --z-* layer", m[1])
		}
	}
}

// TestCornerRadii: corners are one of the --radius* tokens (or square, or
// a circle), so similar elements round alike.
func TestCornerRadii(t *testing.T) {
	css, err := os.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	rs := regexp.MustCompile(`border-radius:\s*([^;}]+)`).FindAllSubmatch(css, -1)
	if len(rs) == 0 {
		t.Fatal("no border-radius found")
	}
	part := regexp.MustCompile(`^(0|50%|var\(--radius(-[a-z]+)?\))$`)
	for _, m := range rs {
		for p := range strings.FieldsSeq(string(m[1])) {
			if !part.MatchString(p) {
				t.Errorf("border-radius: %s is not a --radius* token", m[1])
				break
			}
		}
	}
}

// TestHidingIsTheAttribute: things are hidden with the hidden attribute
// only, never a "hidden" class: htmx puts back the server's classes when it
// settles a swap, and one way to hide is easier to follow than two.
func TestHidingIsTheAttribute(t *testing.T) {
	css, err := os.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	if regexp.MustCompile(`\.hidden\b`).Match(css) {
		t.Error("app.css styles a .hidden class")
	}
	files, _ := filepath.Glob("static/js/*.js")
	tpls, _ := filepath.Glob("templates/*.html")
	class := regexp.MustCompile(`classList\.(add|remove|toggle)\('hidden'|class="[^"]*\bhidden\b|\}\} ?hidden\{\{end\}\}"`)
	for _, f := range append(files, tpls...) {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if m := class.Find(b); m != nil {
			t.Errorf("%s hides with a class: %s", f, m)
		}
	}
}

// TestFontWeights: every font weight is one of the --fw-* tokens (or
// inherit), so emphasis comes in three steps instead of near-duplicates.
func TestFontWeights(t *testing.T) {
	css, err := os.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	ok := regexp.MustCompile(`^(var\(--fw-(normal|strong|heavy)\)|inherit)\s*$`)
	for _, m := range regexp.MustCompile(`font-weight:\s*([^;}]+)`).FindAllSubmatch(css, -1) {
		if !ok.Match(m[1]) {
			t.Errorf("font-weight: %s is not a --fw-* token", m[1])
		}
	}
}

// TestCSSLayout: the stylesheet stays readable and its diffs small: every
// rule takes one selector and one declaration per line, however short, so
// no rule sits on one line and no line runs past 120 characters.
func TestCSSLayout(t *testing.T) {
	css, err := os.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	oneLine := regexp.MustCompile(`\{[^}]*:[^}]*\}`)
	many := regexp.MustCompile(`^\s*[^/*\s][^{]*,[^{]*\{\s*$`)
	for i, line := range strings.Split(string(css), "\n") {
		if n := utf8.RuneCountInString(line); n > 120 {
			t.Errorf("app.css:%d is %d characters long", i+1, n)
		}
		if oneLine.MatchString(line) && !strings.HasPrefix(strings.TrimSpace(line), "/*") {
			t.Errorf("app.css:%d holds a whole rule; give it one declaration per line: %s", i+1, strings.TrimSpace(line))
		}
		if many.MatchString(line) && !strings.Contains(line, "(") {
			t.Errorf("app.css:%d lists several selectors; give each its own line: %s", i+1, strings.TrimSpace(line))
		}
	}
}
