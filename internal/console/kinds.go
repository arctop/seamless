package console

import (
	"fmt"
	"html/template"

	"github.com/arctop/seamless/internal/core"
)

// kindGlossary says, in one line each, what a memory of each kind holds. The
// Memories screen shows the line as a kind chip's and a row's kind tooltip,
// and under each kind group of a project's list, so a bare "stage" or
// "protocol" explains itself. The wording follows the kinds table in
// docs-src/concepts/memory.md; the test beside this file fails when a kind
// core accepts has no line, or a line names a kind core does not have.
var kindGlossary = map[core.MemoryKind]string{
	core.KindConstraint: "A rule any agent must follow, whatever the task. Briefings never drop it.",
	core.KindConvention: "A project's own choice or layout fact: naming, branding, where things live.",
	core.KindRunbook:    "A procedure that works, step by step.",
	core.KindProtocol:   "An agreed way of doing something, and why it was agreed.",
	core.KindGotcha:     "A trap and how to avoid it, led by its symptom.",
	core.KindDecision:   "A choice and its reasoning, with the alternatives it turned down.",
	core.KindRefuted:    "Something believed that turned out false, kept so nobody believes it again.",
	core.KindReference:  "A pointer to something outside Seamless, and what is there.",
	core.KindStage:      "Where a piece of work across sessions stands: its status and what it waits on.",
}

// kindGloss is the glossary line for a memory kind ("" for an unknown kind).
func kindGloss(kind string) string { return kindGlossary[core.MemoryKind(kind)] }

// memKind draws a memory's kind, on every page and in every peek: the kind's
// word with its glossary line as the tooltip, behind a dot in the kind's color
// (console.css's .mem-kind). The word carries the kind; the dot is for the eye
// that runs down a list, so no kind is a filled chip a status could be mistaken
// for. A kind core does not know keeps its word and a gray dot.
func memKind(kind any) template.HTML { return drawKind(kind, kindGloss(fmt.Sprint(kind))) }

// memKindRow is memKind without the tooltip, for a list of hundreds of rows:
// on Retrieval the same few glossary lines, once a row, were 17 KB of the page.
func memKindRow(kind any) template.HTML { return drawKind(kind, "") }

func drawKind(kind any, gloss string) template.HTML {
	k := fmt.Sprint(kind)
	if k == "" {
		return ""
	}
	esc, title := template.HTMLEscapeString(k), ""
	if gloss != "" {
		title = ` title="` + template.HTMLEscapeString(gloss) + `"`
	}
	return template.HTML(`<span class="mem-kind" data-memory-kind="` + esc + `"` + title + `>` + esc + `</span>`) // #nosec G203 -- every part is escaped above
}
