package console

// The impact review's routes: what the seam-mishaps skill reads and writes
// through seam (seam mishaps pending, rate and analysis), and the owner's
// decision on a suggested action. An agent rates what each report cost and
// groups it under a recurring cause; it writes an analysis's words (the
// headline, the causes, the actions, the memory verdicts); the server counts
// everything (the impact mix, each cause's reports, each action's evidence)
// from the ratings, so no figure on the Insights tab is the agent's own.

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/validate"
)

// formBodyMishapDoc bounds a ratings batch or an analysis, sent as one form
// field.
const formBodyMishapDoc int64 = 512 << 10

// The pending list's sizes: its default page and the most one call returns.
const (
	mishapsPendingDefault = 50
	mishapsPendingMax     = 200
)

// mishapsRatingsMax is the most ratings one call writes.
const mishapsRatingsMax = 200

// mishapsAnalysesListed is how many analyses the Insights tab lists, and the
// pending list reads actions from.
const mishapsAnalysesListed = 12

// mishapAnalysisIDPattern is a ULID, as an analysis id is.
var mishapAnalysisIDPattern = regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{26}$`)

// validMishapAnalysisID reports whether s is shaped as an analysis id.
func validMishapAnalysisID(s string) bool { return mishapAnalysisIDPattern.MatchString(s) }

// mishapWindowSpan is a relative window as ?since= names one: a count of hours
// (h), days (d), weeks (w) or months (m, 30 days each).
var mishapWindowSpan = regexp.MustCompile(`^([1-9][0-9]{0,3})([hdwm])$`)

// mishapsWindowWords are the words ?since= takes besides a span and a date.
const mishapsWindowWords = "a span (24h, 7d, 4w, 3m), a date (2026-11-01) or time (RFC 3339), all, or last (since the newest analysis's end, all time before the first)"

// mishapPendingWindow resolves ?since= and ?until= against now: the window a
// rating pass covers. last is the newest analysis's end (latest), or all time
// before the first analysis. until defaults to now and is never later.
func mishapPendingWindow(since, until string, now time.Time, latest *store.MishapAnalysis) (from, to time.Time, label string, err error) {
	to = now
	if until != "" {
		if to, err = parseMishapTime(until); err != nil {
			return from, to, "", fmt.Errorf("invalid until %q: a date (2026-11-01) or time (RFC 3339)", until)
		}
		if to.After(now) {
			to = now
		}
	}
	switch m := mishapWindowSpan.FindStringSubmatch(since); {
	case since == "" || since == "all":
		return time.Time{}, to, "all time", nil
	case since == "last":
		if latest == nil {
			return time.Time{}, to, "all time (no analysis saved yet)", nil
		}
		return latest.Until, to, "since the last analysis", nil
	case m != nil:
		n, err := strconv.Atoi(m[1])
		if err != nil {
			return from, to, "", fmt.Errorf("invalid since %q: %s", since, mishapsWindowWords)
		}
		unit := map[string]time.Duration{"h": time.Hour, "d": 24 * time.Hour, "w": 7 * 24 * time.Hour, "m": 30 * 24 * time.Hour}[m[2]]
		word := map[string]string{"h": "hour", "d": "day", "w": "week", "m": "month"}[m[2]]
		return to.Add(-time.Duration(n) * unit), to, "the last " + plural(n, word, word+"s"), nil
	}
	if from, err = parseMishapTime(since); err != nil {
		return from, to, "", fmt.Errorf("invalid since %q: %s", since, mishapsWindowWords)
	}
	if !from.Before(to) {
		return from, to, "", fmt.Errorf("since %q is not before until", since)
	}
	return from, to, "since " + from.Format("Jan 2, 2006 15:04 MST"), nil
}

// parseMishapTime reads a date or an RFC 3339 time.
func parseMishapTime(s string) (time.Time, error) {
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC(), nil
	}
	t, err := time.Parse("2006-01-02", s)
	return t.UTC(), err
}

// mishapPendingAnswer is GET /console/mishaps/pending: the reports a rating
// pass rates, what it may reuse, and what it costs.
type mishapPendingAnswer struct {
	Window struct {
		Since string `json:"since"`
		Until string `json:"until"`
		Label string `json:"label"`
	} `json:"window"`
	Project string `json:"project,omitempty"`
	// Reports is every report in the window and scope, Rated and Unrated
	// split it; Selected is how many the call selects (the unrated ones, or
	// every one with all), Items the first Limit of them, oldest first.
	Reports  int                 `json:"reports"`
	Rated    int                 `json:"rated"`
	Unrated  int                 `json:"unrated"`
	Selected int                 `json:"selected"`
	Limit    int                 `json:"limit"`
	Items    []mishapPendingItem `json:"items"`
	// EstimateTokens is a rough count of the model tokens rating every
	// selected report and writing the analysis takes.
	EstimateTokens int `json:"estimateTokens"`
	// Causes are the cause keys earlier ratings used, most used first: reuse
	// one for the same cause rather than coin another.
	Causes []mishapPendingCause `json:"causes"`
	// Actions are the actions earlier analyses suggested, newest first, with
	// the owner's decision on each: suggest an open one again by its key when
	// it still holds, and read a done one's recurrence before suggesting it.
	Actions []mishapPendingAction `json:"actions"`
	// LastAnalysis is the newest analysis, nil before the first.
	LastAnalysis *mishapPendingLast `json:"lastAnalysis,omitempty"`
	// Scale is the impact scale the ratings use, Kinds the action kinds an
	// analysis takes, Verdicts its memory verdicts.
	Scale    []mishapScaleStep `json:"scale"`
	Kinds    []string          `json:"actionKinds"`
	Verdicts []string          `json:"memoryVerdicts"`
}

type mishapPendingItem struct {
	ID          string            `json:"id"`
	At          time.Time         `json:"ts"`
	Project     string            `json:"project,omitempty"`
	Type        string            `json:"type,omitempty"`
	Attribution string            `json:"attribution,omitempty"`
	Text        string            `json:"text"`
	Session     string            `json:"session,omitempty"`
	Memories    []string          `json:"memories,omitempty"`
	Rating      *mishapRatingView `json:"rating,omitempty"`
}

type mishapPendingCause struct {
	Key   string    `json:"key"`
	Count int       `json:"count"`
	Last  time.Time `json:"last"`
}

type mishapPendingAction struct {
	Key      string `json:"key"`
	Title    string `json:"title"`
	Kind     string `json:"kind"`
	State    string `json:"state"`
	Analysis string `json:"analysis"`
	// Since is when the owner made the decision, for a done or dismissed one.
	Since *time.Time `json:"since,omitempty"`
}

type mishapPendingLast struct {
	ID    string    `json:"id"`
	At    time.Time `json:"at"`
	Since string    `json:"since"`
	Until time.Time `json:"until"`
}

type mishapScaleStep struct {
	Impact  string `json:"impact"`
	Meaning string `json:"meaning"`
}

// mishapsPending is GET /console/mishaps/pending (JSON only): the reports in
// the window and scope that a rating pass rates, oldest first.
func (s *Service) mishapsPending(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	v := r.URL.Query()
	get := func(k string) string { return strings.TrimSpace(v.Get(k)) }
	db := s.db(ctx)
	analyses, err := store.ListMishapAnalyses(ctx, db, mishapsAnalysesListed)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	var latest *store.MishapAnalysis
	if len(analyses) > 0 {
		latest = &analyses[0]
	}
	now := time.Now().UTC()
	from, to, label, err := mishapPendingWindow(get("since"), get("until"), now, latest)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	limit := mishapsPendingDefault
	if raw := get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > mishapsPendingMax {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("invalid limit %q: 1 to %d", raw, mishapsPendingMax)})
			return
		}
		limit = n
	}
	all := false
	switch raw := get("all"); raw {
	case "":
	case "1", "true":
		all = true
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("invalid all %q: 1 or true", raw)})
		return
	}
	f := store.MishapFilter{Since: from, Until: to}
	var ans mishapPendingAnswer
	if p := get("project"); p != "" {
		slug, err := validate.Project(p)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("invalid project %q: a project's slug, or global", p)})
			return
		}
		f.Project, f.ByProject = slug, true
		ans.Project = cmp.Or(slug, validate.GlobalProject)
	}
	byImpact, err := store.CountMishapImpacts(ctx, db, f)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	for i, n := range byImpact {
		ans.Reports += n
		if i == "" {
			ans.Unrated += n
		}
	}
	ans.Rated = ans.Reports - ans.Unrated
	if !all {
		f.Impact = core.MishapNotRated
	}
	ans.Selected = ans.Unrated
	if all {
		ans.Selected = ans.Reports
	}
	ans.Limit = limit
	if !from.IsZero() {
		ans.Window.Since = core.FormatTime(from)
	}
	ans.Window.Until, ans.Window.Label = core.FormatTime(to), label

	// Oldest first: a pass works forward through time, and a scheduled pass
	// that stops at its limit leaves the newest reports for the next.
	stamps, err := store.ListMishapStamps(ctx, db, f)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	ids := make(map[string]bool, limit)
	for _, st := range stamps[:min(len(stamps), limit)] {
		ids[st.ID] = true
	}
	f.Limit = ans.Selected + 1
	reports, err := store.ListMishaps(ctx, db, f)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	mems, err := s.mishapMemories(ctx, reports, nil)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	sessOf := s.sourceSessionResolver(ctx)
	textBytes := 0
	for _, rep := range reports {
		textBytes += len(rep.Description)
		if !ids[rep.ID] {
			continue
		}
		it := mishapPendingItem{ID: rep.ID, At: rep.At, Project: cmp.Or(rep.Project, validate.GlobalProject), Type: string(rep.Type),
			Attribution: rep.Attribution, Text: core.MishapText(rep.Description, rep.Type)}
		if rep.SessionID != "" {
			it.Session = cmp.Or(sessOf(rep.SessionID).Name, rep.SessionID)
		}
		for _, id := range uniqueIDs(rep.ItemIDs) {
			if m := mems[id]; m.Name != "" {
				it.Memories = append(it.Memories, m.Name)
			}
		}
		if rt := rep.Rating; rt != nil {
			it.Rating = &mishapRatingView{Impact: string(rt.Impact), Why: rt.Why, Cause: rt.Cause,
				SuggestedType: string(rt.SuggestedType), Model: rt.Model, RatedAt: rt.RatedAt}
		}
		ans.Items = append(ans.Items, it)
	}
	slices.SortFunc(ans.Items, func(a, b mishapPendingItem) int { return cmp.Or(a.At.Compare(b.At), cmp.Compare(a.ID, b.ID)) })
	ans.EstimateTokens = mishapTokenEstimate(ans.Selected, textBytes)

	causes, err := store.ListMishapCauses(ctx, db, store.MishapFilter{}, 80)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	for _, c := range causes {
		ans.Causes = append(ans.Causes, mishapPendingCause{Key: c.Cause, Count: c.Count, Last: c.Last})
	}
	decisions, err := store.MishapActionDecisions(ctx, db)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	seen := map[string]bool{}
	for _, a := range analyses {
		p, err := store.DecodeMishapPayload(a.Payload)
		if err != nil {
			s.serverError(w, r, fmt.Errorf("analysis %s: %w", a.ID, err))
			return
		}
		for _, act := range p.Actions {
			if seen[act.Key] {
				continue
			}
			seen[act.Key] = true
			pa := mishapPendingAction{Key: act.Key, Title: act.Title, Kind: act.Kind, State: store.MishapActionOpen, Analysis: a.ID}
			if d, ok := decisions[act.Key]; ok {
				at := d.ChangedAt
				pa.State, pa.Since = d.State, &at
			}
			ans.Actions = append(ans.Actions, pa)
		}
	}
	if latest != nil {
		ans.LastAnalysis = &mishapPendingLast{ID: latest.ID, At: latest.CreatedAt, Until: latest.Until}
		if !latest.Since.IsZero() {
			ans.LastAnalysis.Since = core.FormatTime(latest.Since)
		}
	}
	for i := len(core.MishapImpacts) - 1; i >= 0; i-- {
		lvl := core.MishapImpacts[i]
		ans.Scale = append(ans.Scale, mishapScaleStep{Impact: string(lvl), Meaning: lvl.Meaning()})
	}
	ans.Kinds, ans.Verdicts = store.MishapActionKinds, store.MishapMemoryVerdicts
	if ans.Items == nil {
		ans.Items = []mishapPendingItem{}
	}
	writeJSON(w, http.StatusOK, ans)
}

// mishapTokenEstimate is a rough count of the model tokens a pass over n
// reports takes, textBytes being the selected reports' text: reading each
// report (about four bytes a token, with its id and metadata), writing its
// rating, and a fixed part for the skill, the context and the analysis.
func mishapTokenEstimate(n, textBytes int) int {
	if n == 0 {
		return 0
	}
	return textBytes/4 + n*90 + 12000
}

// mishapRatingsDoc is what seam mishaps rate sends: the rating session (its
// name, as its briefing names it, or its id), the model it runs on, and the
// ratings.
type mishapRatingsDoc struct {
	Session string            `json:"session,omitempty"`
	Model   string            `json:"model,omitempty"`
	Ratings []mishapRatingDoc `json:"ratings"`
}

type mishapRatingDoc struct {
	ID     string `json:"id"`
	Impact string `json:"impact"`
	Why    string `json:"why"`
	Cause  string `json:"cause,omitempty"`
	// Type is the type an agent suggests for an untyped report, named as
	// the rating's view names it.
	Type string `json:"suggestedType,omitempty"`
}

// mishapModelMax bounds a model name.
const mishapModelMax = 80

// decodeMishapDoc reads the form's doc field into v, strictly: a field v does
// not know is an error, as present-but-uninterpretable input is everywhere.
func decodeMishapDoc(r *http.Request, v any) error {
	raw := r.PostFormValue("doc")
	if strings.TrimSpace(raw) == "" {
		return errors.New("doc is required: the JSON document, as seam sends it")
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("doc is not the document this route takes: %w", err)
	}
	if dec.More() {
		return errors.New("doc holds more than one JSON value")
	}
	return nil
}

// mishapRater resolves a document's session and model: the session by name or
// id through the request's handle ("" when the document names none), the
// model as written.
func (s *Service) mishapRater(ctx context.Context, session, model string) (id string, err error) {
	if len(model) > mishapModelMax || strings.ContainsAny(model, "\r\n") {
		return "", fmt.Errorf("model must be one line of at most %d bytes", mishapModelMax)
	}
	session = strings.TrimSpace(session)
	if session == "" {
		return "", nil
	}
	db := s.db(ctx)
	if sess, ok, err := store.SessionByName(ctx, db, session); err != nil {
		return "", err
	} else if ok {
		return sess.ID, nil
	}
	if sess, ok, err := store.SessionByID(ctx, db, session); err != nil {
		return "", err
	} else if ok {
		return sess.ID, nil
	}
	return "", fmt.Errorf("session %q: no such session: name the session on your briefing's Seam session line, or leave it out", session)
}

// mishapsRate is POST /console/mishaps/ratings: an agent's ratings of a batch
// of reports. Every rating is checked first and the problems answered
// together, so a batch with one wrong line writes nothing and says what to
// fix; then they are written in one transaction (store.RateMishaps), and
// mishaps.rated recorded.
func (s *Service) mishapsRate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var doc mishapRatingsDoc
	if err := decodeMishapDoc(r, &doc); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	by, err := s.mishapRater(ctx, doc.Session, doc.Model)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if len(doc.Ratings) == 0 || len(doc.Ratings) > mishapsRatingsMax {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": fmt.Sprintf("ratings holds %d: send 1 to %d at a time", len(doc.Ratings), mishapsRatingsMax)})
		return
	}
	var problems []string
	ins := make([]store.MishapRatingInput, 0, len(doc.Ratings))
	seen := map[string]bool{}
	for i, rd := range doc.Ratings {
		in := store.MishapRatingInput{EventID: strings.TrimSpace(rd.ID), Impact: core.MishapImpact(rd.Impact), Why: rd.Why,
			Cause: rd.Cause, SuggestedType: core.MishapType(rd.Type)}
		msg := in.Check()
		if msg == "" && seen[in.EventID] {
			msg = "the report is rated twice in this batch"
		}
		seen[in.EventID] = true
		if msg != "" {
			problems = append(problems, fmt.Sprintf("ratings[%d] (%s): %s", i, cmp.Or(in.EventID, "no id"), msg))
			continue
		}
		ins = append(ins, in)
	}
	if len(problems) > 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "nothing was written: " + strings.Join(problems, "; "), "problems": problems})
		return
	}
	res, err := store.RateMishaps(ctx, s.db(ctx), s.writeDB(), ins, by, strings.TrimSpace(doc.Model), time.Now().UTC())
	if errors.Is(err, store.ErrMishapNotFound) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "nothing was written: " + strings.TrimPrefix(err.Error(), "store.RateMishaps: ") +
			": name a report's id as seam mishaps pending lists it"})
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if s.cfg.Events != nil {
		if _, err := s.eventLog(ctx).Record(ctx, core.Event{Kind: store.EventMishapsRated, SessionID: by,
			Payload: map[string]any{"rated": res.Rated, "rerated": res.Rerated, "model": strings.TrimSpace(doc.Model)}}); err != nil {
			s.logger.Warn("console: record mishaps rated", "error", err)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"rated": res.Rated, "rerated": res.Rerated})
}

// mishapsAnalyze is POST /console/mishaps/analyses: an agent's analysis of
// the reports it rated. The document is checked (every problem answered at
// once), its window read, the counts made from the ratings in it, and the
// whole saved; mishaps.analyzed is recorded.
func (s *Service) mishapsAnalyze(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var doc store.MishapAnalysisDoc
	if err := decodeMishapDoc(r, &doc); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	bad := func(msg string) { writeJSON(w, http.StatusBadRequest, map[string]string{"error": msg}) }
	by, err := s.mishapRater(ctx, doc.Session, doc.Model)
	if err != nil {
		bad(err.Error())
		return
	}
	if problems := doc.Check(); len(problems) > 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "the analysis was not saved: " + strings.Join(problems, "; "), "problems": problems})
		return
	}
	now := time.Now().UTC()
	until, err := parseMishapTime(strings.TrimSpace(doc.Until))
	if err != nil {
		bad(fmt.Sprintf("until %q: the window's end as seam mishaps pending gave it", doc.Until))
		return
	}
	if until.After(now) {
		until = now
	}
	f := store.MishapFilter{Until: until}
	if raw := strings.TrimSpace(doc.Since); raw != "" {
		if f.Since, err = parseMishapTime(raw); err != nil || !f.Since.Before(until) {
			bad(fmt.Sprintf("since %q: the window's start as seam mishaps pending gave it, before until (empty for all time)", doc.Since))
			return
		}
	}
	if p := strings.TrimSpace(doc.Project); p != "" {
		slug, err := validate.Project(p)
		if err != nil {
			bad(fmt.Sprintf("project %q: a project's slug, or global", p))
			return
		}
		f.Project, f.ByProject = slug, true
	}
	a, payload, err := store.AnalyzeMishaps(ctx, s.db(ctx), s.writeDB(), store.MishapAnalyzeInput{Doc: doc, Filter: f, By: by, Model: doc.Model, Now: now})
	if errors.Is(err, store.ErrMishapWindowEmpty) {
		bad("the window holds no report: pass the since and until seam mishaps pending gave you")
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if s.cfg.Events != nil {
		if _, err := s.eventLog(ctx).Record(ctx, core.Event{Kind: store.EventMishapsAnalyzed, SessionID: by,
			Payload: map[string]any{"analysis": a.ID, "reports": payload.Stats.Reports, "model": a.Model}}); err != nil {
			s.logger.Warn("console: record mishaps analyzed", "error", err)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": a.ID, "href": mishapsPath + "?tab=insights&analysis=" + a.ID,
		"reports": payload.Stats.Reports, "rated": payload.Stats.Rated, "unrated": payload.Stats.Reports - payload.Stats.Rated})
}

// mishapsAction is POST /console/mishaps/actions: the owner's decision on a
// suggested action -- done, dismissed, or open again -- by its key, made from
// the analysis that suggested it. A form returns to the page it came from.
func (s *Service) mishapsAction(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	key := strings.TrimSpace(r.PostFormValue("key"))
	state := strings.TrimSpace(r.PostFormValue("state"))
	analysis := strings.TrimSpace(r.PostFormValue("analysis"))
	if !slices.Contains(store.MishapActionStates, state) {
		s.formError(w, r, http.StatusBadRequest, fmt.Sprintf("invalid state %q: valid values are %s", state, strings.Join(store.MishapActionStates, ", ")))
		return
	}
	if !validMishapAnalysisID(analysis) {
		s.formError(w, r, http.StatusBadRequest, "analysis must be the id of the analysis that suggested the action")
		return
	}
	a, err := store.MishapAnalysisByID(ctx, s.db(ctx), analysis)
	if errors.Is(err, store.ErrMishapNotFound) {
		s.formError(w, r, http.StatusNotFound, "no such analysis")
		return
	}
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	p, err := store.DecodeMishapPayload(a.Payload)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	i := slices.IndexFunc(p.Actions, func(x store.MishapActionDoc) bool { return x.Key == key })
	if i < 0 {
		s.formError(w, r, http.StatusNotFound, fmt.Sprintf("the analysis suggests no action %q", key))
		return
	}
	if err := store.SetMishapAction(ctx, s.db(ctx), s.writeDB(), key, state, analysis, time.Now().UTC()); err != nil {
		s.serverError(w, r, err)
		return
	}
	if wantsJSON(r) {
		writeJSON(w, http.StatusOK, map[string]string{"key": key, "state": state})
		return
	}
	msg := map[string]string{store.MishapActionDone: "Marked done: ", store.MishapActionDismissed: "Dismissed: ",
		store.MishapActionOpen: "Open again: "}[state] + p.Actions[i].Title
	http.Redirect(w, r, mishapsBack(r, msg), http.StatusSeeOther)
}

// compactJSON is v as one line of JSON, for a copy text.
func compactJSON(v any) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return ""
	}
	return strings.TrimSpace(b.String())
}
