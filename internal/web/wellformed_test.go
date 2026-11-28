package web

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

// voidElements have no end tag.
var voidElements = map[string]bool{"area": true, "base": true, "br": true, "col": true, "embed": true, "hr": true, "img": true, "input": true, "link": true, "meta": true, "source": true, "track": true, "wbr": true}

// blockElements may not sit inside a <p> (the parser would close it).
var blockElements = map[string]bool{"address": true, "article": true, "aside": true, "details": true, "div": true, "dl": true, "fieldset": true, "figure": true, "footer": true, "form": true, "h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true, "header": true, "hr": true, "main": true, "nav": true, "ol": true, "p": true, "pre": true, "section": true, "table": true, "ul": true}

// malformed lists what a browser would silently repair in body as the
// server wrote it: end tags that do not close the open element, block
// elements inside a <p>, and elements left open. A browser's DOM hides these.
func malformed(body string) []string {
	z := html.NewTokenizer(strings.NewReader(body))
	var open, issues []string
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			break
		}
		tok := z.Token()
		switch tt {
		case html.StartTagToken:
			if blockElements[tok.Data] && len(open) > 0 && open[len(open)-1] == "p" {
				issues = append(issues, fmt.Sprintf("<%s> inside <p>", tok.Data))
			}
			if voidElements[tok.Data] {
				continue
			}
			if tok.Data == "script" { // its text is not markup
				for z.Next() != html.EndTagToken {
				}
				continue
			}
			open = append(open, tok.Data)
		case html.EndTagToken:
			if n := len(open); n > 0 && open[n-1] == tok.Data {
				open = open[:n-1]
				continue
			}
			issues = append(issues, fmt.Sprintf("</%s> while <%s> is open", tok.Data, strings.Join(open[max(0, len(open)-1):], "")))
			for i := len(open) - 1; i >= 0; i-- {
				if open[i] == tok.Data {
					open = open[:i]
					break
				}
			}
		}
	}
	if len(open) > 0 {
		issues = append(issues, "left open: "+strings.Join(open, " > "))
	}
	return issues
}

// TestHTMLWellFormed: the pages and fragments the server writes are well
// formed as written, so what the browser builds is what the templates say.
func TestHTMLWellFormed(t *testing.T) {
	x := newTestExplorer(t)
	bodies := map[string]string{}
	for _, p := range []string{
		"~/explore?type=document&id=doc-0007", "~/explore/type?type=document", "~/explore/instance?object=document:doc-0007",
		"~/check?user=user:eng-002&relation=can_view&object=document:doc-0007", "~/model", "~/scenarios", "~/changes?range=24h",
		"~/search?field=object&mode=form&type=document&q=doc-00",
	} {
		_, bodies[p] = x.get(p, http.StatusOK)
	}
	_, bodies["check result"] = x.post("~/check/run", url.Values{"user": {"user:eng-002"}, "relation": {"can_view"}, "object": {"document:doc-0007"}})
	_, bodies["denied check result"] = x.post("~/check/run", url.Values{"user": {"user:mallory"}, "relation": {"can_view"}, "object": {"document:doc-0004"}})
	for name, body := range bodies {
		if issues := malformed(body); len(issues) > 0 {
			t.Errorf("%s:\n  %s", name, strings.Join(issues, "\n  "))
		}
	}
	// The checker itself finds what it should.
	if got := malformed(`<p><div>x</div></p><span><b>y</span>`); len(got) != 2 {
		t.Errorf("malformed missed problems: %q", got)
	}
}
