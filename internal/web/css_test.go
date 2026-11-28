package web

import (
	"os"
	"regexp"
	"strings"
	"testing"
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
			rule := regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(sel) + `[ ,][^{]*\{([^}]*)\}`).FindSubmatch(css)
			if rule == nil {
				t.Errorf("no rule for %s", sel)
			} else if !strings.Contains(string(rule[1]), "var("+tok+")") {
				t.Errorf("%s does not use var(%s)", sel, tok)
			}
		}
	}
}
