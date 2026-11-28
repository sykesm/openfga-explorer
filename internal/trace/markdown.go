package trace

import (
	"fmt"
	"strings"
)

// Markdown writes a check for a ticket or a chat: the decision in bold and
// why in one sentence, the steps numbered from the user up (✗ marks a step
// saying why something does not hold), and the text trace as a code block.
// A link back to the check ends it when one is given.
func (t *Trace) Markdown(ex Explanation, link string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "**%s**", verdictLabel(t.Decision()))
	if ex.Lead != "" {
		b.WriteString(": " + ex.Lead)
	}
	b.WriteString("\n")
	if len(ex.Steps) > 0 {
		b.WriteString("\nWhy:\n")
		for i, s := range ex.Steps {
			mark := ""
			if s.Reason {
				mark = "✗ "
			}
			fmt.Fprintf(&b, "%d. %s%s\n", i+1, mark, s.Text)
		}
	}
	fmt.Fprintf(&b, "\n```text\n%s\n```\n", strings.TrimSpace(t.Text()))
	if link != "" {
		fmt.Fprintf(&b, "\nPermalink: %s\n", link)
	}
	return b.String()
}

// verdictLabel is how a decision is headed: ✓ Allowed, ✗ Denied, or
// ? Undecided when the walk could not decide.
func verdictLabel(o Outcome) string {
	switch o {
	case Allowed:
		return "✓ Allowed"
	case Denied:
		return "✗ Denied"
	default:
		return "? Undecided"
	}
}
