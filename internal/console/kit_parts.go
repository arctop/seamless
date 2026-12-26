package console

import "fmt"

// The kit's parts (templates/kit_shared.html; their look is console.css's kit
// layer). Each func here builds the model one of those templates draws, and
// refuses a variant the kit does not have: a template mistake fails the
// render instead of drawing a part nobody styled.

// kitTones are the state chip's tones.
var kitTones = map[string]bool{"plain": true, "ok": true, "wait": true, "danger": true, "brand": true, "quiet": true}

// kitNoticeIcons are the notice's four kinds and the mark each wears.
var kitNoticeIcons = map[string]string{"info": "info", "attention": "triangle-alert", "danger": "triangle-alert", "ok": "circle-check"}

// kitToneOf maps the tone words the older chips wear (.kind, .badge) to the
// chip's tones.
var kitToneOf = map[string]string{"": "plain", "ok": "ok", "warn": "wait", "danger": "danger", "brand": "brand", "accent": "brand", "faint": "quiet"}

// kitTone is the chip's tone for an older tone word, so that a view which
// still names "warn" draws the kit's chip:
// <span class="kit-chip is-{{kitTone (planTone .Status)}}">. A word the
// table lacks fails the render.
func kitTone(word string) (string, error) {
	tone, ok := kitToneOf[word]
	if !ok {
		return "", fmt.Errorf("kitTone: no chip tone for %q (want none, ok, warn, danger, brand, accent or faint)", word)
	}
	return tone, nil
}

type kitChipModel struct{ Tone, Label string }

// kitChip is the chip's model: {{template "kit-chip" (kitChip "wait" "Waiting")}}.
func kitChip(tone, label string) (kitChipModel, error) {
	if !kitTones[tone] {
		return kitChipModel{}, fmt.Errorf("kitChip: unknown tone %q (want plain, ok, wait, danger, brand or quiet)", tone)
	}
	return kitChipModel{Tone: tone, Label: label}, nil
}

type kitTagModel struct{ Label, Href string }

// kitTag is the tag's model, a link when href is set:
// {{template "kit-tag" (kitTag "plan:console-next" "/console/plans/console-next")}}.
func kitTag(label, href string) kitTagModel { return kitTagModel{Label: label, Href: href} }

type kitHeadModel struct {
	Icon, Title, Gloss string
	Count              any
}

// kitHead is a section head's model: the glyph (or none), the title, the
// gloss (or none) and optionally the count at its end.
func kitHead(glyph, title, gloss string, count ...any) (kitHeadModel, error) {
	if glyph != "" {
		if _, ok := lucidePaths[glyph]; !ok {
			return kitHeadModel{}, fmt.Errorf("kitHead: no glyph named %q", glyph)
		}
	}
	h := kitHeadModel{Icon: glyph, Title: title, Gloss: gloss}
	if len(count) > 0 {
		h.Count = count[0]
	}
	return h, nil
}

type kitStatModel struct {
	Label, Delta string
	Num          any
	Hero         bool
}

// kitStat is a stat tile's model: the label, the number, what moved (or
// nothing), and "hero" for the page's one large number.
func kitStat(label string, num any, delta string, variant ...string) (kitStatModel, error) {
	s := kitStatModel{Label: label, Num: num, Delta: delta}
	for _, v := range variant {
		if v != "hero" {
			return kitStatModel{}, fmt.Errorf("kitStat: unknown variant %q (want hero)", v)
		}
		s.Hero = true
	}
	return s, nil
}

type kitNoticeModel struct{ Kind, Icon, Text string }

// kitNotice is a notice's model: {{template "kit-notice" (kitNotice "attention" "The lease lapsed.")}}.
func kitNotice(kind, text string) (kitNoticeModel, error) {
	glyph, ok := kitNoticeIcons[kind]
	if !ok {
		return kitNoticeModel{}, fmt.Errorf("kitNotice: unknown kind %q (want info, attention, danger or ok)", kind)
	}
	return kitNoticeModel{Kind: kind, Icon: glyph, Text: text}, nil
}

type kitProgressModel struct {
	Done, Doing int
	Label       string
}

// kitProgress is the progress bar's model: the share done and the share under
// way, each of a hundred and held to it together, and what the bar says to a
// reader who cannot see it.
func kitProgress(done, doing int, label string) kitProgressModel {
	done = min(max(done, 0), 100)
	doing = min(max(doing, 0), 100-done)
	return kitProgressModel{Done: done, Doing: doing, Label: label}
}

type kitFact struct{ Key, Value string }

// kitFacts is the facts list's model, from keys and values in turn:
// {{template "kit-facts" (kitFacts "Project" .Project "Plan" .Plan)}}. A pair
// with no value is left out.
func kitFacts(pairs ...string) ([]kitFact, error) {
	if len(pairs)%2 != 0 {
		return nil, fmt.Errorf("kitFacts: %d words, and a fact is a key and a value", len(pairs))
	}
	var out []kitFact
	for i := 0; i < len(pairs); i += 2 {
		if pairs[i+1] != "" {
			out = append(out, kitFact{Key: pairs[i], Value: pairs[i+1]})
		}
	}
	return out, nil
}
