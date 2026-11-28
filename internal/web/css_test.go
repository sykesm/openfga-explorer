package web

import (
	"os"
	"regexp"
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
