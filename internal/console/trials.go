package console

// Trials are half of the Labs screen (labs.go): the rail's rows under each lab,
// filterable by ?lab= and ?outcome=, and the reader's one trial, its full
// expected-vs-actual record and its structured metrics. Outcomes are free-form
// by design, so ?outcome= is an exact-match filter rather than a validated
// enum; the seg offers the conventional values.

import (
	"context"
	"html/template"
	"net/http"
	"net/url"
	"sort"
	"time"

	"github.com/arctop/seamless/internal/core"
	"github.com/arctop/seamless/internal/store"
)

// trialsPath is the address of a trial's page, and of the trials as JSON; a
// browser that asks for the list is sent to the Labs screen.
const trialsPath = "/console/trials"

// trialListLimit caps the rail; QueryTrials returns newest first, so the cut
// drops the oldest.
const trialListLimit = 200

// trialOutcomeSegs are the outcome filters the rail's seg offers: everything,
// then the conventional outcome values. Free-form outcomes remain reachable by
// URL (?outcome=<anything>); the seg simply shows no active entry then.
var trialOutcomeSegs = []string{"", "pass", "fail", "partial", "inconclusive"}

// trialRow is a display projection of one trial for the rail.
type trialRow struct {
	ID       string    `json:"id"`
	Lab      string    `json:"lab"`
	Title    string    `json:"title"`
	Outcome  string    `json:"outcome,omitempty"`
	Project  string    `json:"project,omitempty"`
	Favorite bool      `json:"favorite,omitempty"`
	Metrics  int       `json:"metrics,omitempty"` // structured metric count
	Account  string    `json:"account,omitempty"` // restricted account that recorded it ("" = owner)
	Created  time.Time `json:"created"`
}

// trialLabGroup is one lab's trials in the rail, ordered newest first; groups
// themselves follow the newest trial across the filtered list.
type trialLabGroup struct {
	Lab    string     `json:"lab"`
	Count  int        `json:"count"`
	Trials []trialRow `json:"trials"`
}

// trialsData is the filtered list, grouped by lab: the rail's trials, and the
// JSON answer of /console/trials.
type trialsData struct {
	Groups []trialLabGroup `json:"groups"`
	Count  int             `json:"count"`
	// Total is every trial the filters match; Count is the newest of them the
	// rail draws, at most trialListLimit.
	Total   int    `json:"total"`
	Lab     string `json:"lab,omitempty"`     // active ?lab= filter
	Outcome string `json:"outcome,omitempty"` // active ?outcome= filter
	// QS is the ?lab=&outcome= suffix rail links carry so the active filter
	// survives a selection change ("" when both are unset).
	QS string `json:"-"`
}

// trialDetailData is the single-trial payload: the record's what-changed /
// expected / actual sections rendered as markdown, its structured metrics, and
// its provenance (lab, project, recording session).
type trialDetailData struct {
	ID          string        `json:"id"`
	Lab         string        `json:"lab"`
	Title       string        `json:"title"`
	Outcome     string        `json:"outcome,omitempty"`
	Project     string        `json:"project,omitempty"`
	Favorite    bool          `json:"favorite,omitempty"`
	Changes     template.HTML `json:"-"`
	ChangesText string        `json:"changes,omitempty"`
	Expected    template.HTML `json:"-"`
	ExpText     string        `json:"expected,omitempty"`
	Actual      template.HTML `json:"-"`
	ActText     string        `json:"actual,omitempty"`
	Metrics     []kvPair      `json:"metrics,omitempty"`
	SessionID   string        `json:"sessionId,omitempty"`
	SessionName string        `json:"sessionName,omitempty"`
	SessionFace *bdFace       `json:"-"`                 // the recording session's face (agent_face.go)
	Account     string        `json:"account,omitempty"` // restricted account that recorded it ("" = owner)
	Created     time.Time     `json:"created"`
}

// trialsQS renders the ?lab=&outcome= suffix rail links carry so a selection
// change keeps the active filters ("" when both are unset).
func trialsQS(lab, outcome string) string {
	v := url.Values{}
	if lab != "" {
		v.Set("lab", lab)
	}
	if outcome != "" {
		v.Set("outcome", outcome)
	}
	if len(v) == 0 {
		return ""
	}
	return "?" + v.Encode()
}

// trialsPage assembles the lab-grouped trial list for the given filters.
func (s *Service) trialsPage(ctx context.Context, lab, outcome string) (trialsData, error) {
	trials, err := store.QueryTrials(ctx, s.db(ctx), store.TrialFilter{
		Lab: lab, Outcome: outcome, Limit: trialListLimit,
	})
	if err != nil {
		return trialsData{}, err
	}
	data := trialsData{Lab: lab, Outcome: outcome, Count: len(trials), Total: len(trials), QS: trialsQS(lab, outcome)}
	if len(trials) == trialListLimit {
		// The rail is cut: the head counts every match, not the cut.
		if data.Total, err = store.CountTrials(ctx, s.db(ctx), store.TrialFilter{Lab: lab, Outcome: outcome}); err != nil {
			return trialsData{}, err
		}
	}
	// Group by lab, preserving the newest-first order both across groups (a
	// group sits where its newest trial does) and within each group.
	idx := map[string]int{}
	for _, tr := range trials {
		row := trialRow{
			ID: tr.ID, Lab: tr.Lab, Title: tr.Title, Outcome: string(tr.Outcome),
			Project: tr.ProjectSlug, Favorite: tr.Favorite,
			Metrics: len(tr.Metrics), Account: tr.Account, Created: tr.CreatedAt,
		}
		i, ok := idx[tr.Lab]
		if !ok {
			i = len(data.Groups)
			idx[tr.Lab] = i
			data.Groups = append(data.Groups, trialLabGroup{Lab: tr.Lab})
		}
		data.Groups[i].Trials = append(data.Groups[i].Trials, row)
		data.Groups[i].Count++
	}
	return data, nil
}

// trialsList is GET /console/trials: the filtered list for a client that asks
// for JSON, and the Labs screen with the same filters for a browser.
func (s *Service) trialsList(w http.ResponseWriter, r *http.Request) {
	if !wantsJSON(r) {
		http.Redirect(w, r, joinQuery(labsPath, r.URL.RawQuery), http.StatusFound)
		return
	}
	q := r.URL.Query()
	data, err := s.trialsPage(r.Context(), q.Get("lab"), q.Get("outcome"))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, data)
}

// trialDetailData projects a trial into its detail payload. The what-changed /
// expected / actual sections get the same markdown treatment as task bodies,
// scoped to the trial's project; the metrics map flattens into sorted rows.
func (s *Service) trialDetailData(ctx context.Context, tr core.Trial) trialDetailData {
	d := trialDetailData{
		ID: tr.ID, Lab: tr.Lab, Title: tr.Title, Outcome: string(tr.Outcome),
		Project: tr.ProjectSlug, Favorite: tr.Favorite,
		SessionID: tr.SessionID, Account: tr.Account, Created: tr.CreatedAt,
		ChangesText: tr.Changes, ExpText: tr.Expected, ActText: tr.Actual,
	}
	if tr.Changes != "" {
		d.Changes = s.renderBody(ctx, tr.Changes, tr.ProjectSlug)
	}
	if tr.Expected != "" {
		d.Expected = s.renderBody(ctx, tr.Expected, tr.ProjectSlug)
	}
	if tr.Actual != "" {
		d.Actual = s.renderBody(ctx, tr.Actual, tr.ProjectSlug)
	}
	keys := make([]string, 0, len(tr.Metrics))
	for k := range tr.Metrics {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if v := stringifyValue(tr.Metrics[k]); v != "" {
			d.Metrics = append(d.Metrics, kvPair{Key: k, Value: v})
		}
	}
	// Provenance: the recording session, resolved best-effort for its name.
	if tr.SessionID != "" {
		if sess, ok, serr := store.SessionByID(ctx, s.db(ctx), tr.SessionID); serr != nil {
			s.logger.Warn("console: trial session", "id", tr.SessionID, "error", serr)
		} else if ok {
			d.SessionName, d.SessionFace = sess.Name, faceIn(sess)
		}
	}
	return d
}

// trialDetailByID loads a trial and projects it into its detail payload.
// found=false means no such trial.
func (s *Service) trialDetailByID(ctx context.Context, id string) (trialDetailData, bool, error) {
	tr, ok, err := store.TrialByID(ctx, s.db(ctx), id)
	if err != nil || !ok {
		return trialDetailData{}, ok, err
	}
	return s.trialDetailData(ctx, tr), true, nil
}

func (s *Service) trialDetail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := r.PathValue("id")
	d, found, err := s.trialDetailByID(ctx, id)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if !found {
		s.notFound(w, r, "No trial with id "+id+".")
		return
	}
	if wantsJSON(r) {
		writeJSON(w, http.StatusOK, d)
		return
	}
	if r.URL.Query().Get("peek") == "1" {
		s.renderFragment(w, r, "trial", d)
		return
	}
	if r.URL.Query().Get("reader") == "1" {
		s.renderReader(w, r, "labs", "trial-reader", d)
		return
	}
	// Default: the Labs screen with this trial open in the reader, keeping
	// whatever filters the URL carries.
	data, err := s.labsScreen(ctx, r.URL.Query().Get("lab"), r.URL.Query().Get("outcome"))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	data.Trial = &d
	s.render(w, r, "labs", pageData{Title: "Trial " + shortID(id), Active: "labs", Data: data})
}

// outcomeTone maps a trial outcome to a badge tone class: pass green, fail red,
// partial amber; inconclusive and free-form outcomes stay neutral.
func outcomeTone(outcome string) string {
	switch outcome {
	case string(core.OutcomePass):
		return "ok"
	case string(core.OutcomeFail):
		return "danger"
	default: // partial and inconclusive ask nothing of the owner
		return ""
	}
}

// outcomeSegs builds the Trials rail's outcome selector entries, flagging the
// active one.
type outcomeSeg struct {
	Key    string
	Label  string
	Active bool
}

func outcomeSegs(active string) []outcomeSeg {
	out := make([]outcomeSeg, 0, len(trialOutcomeSegs))
	for _, k := range trialOutcomeSegs {
		label := k
		if k == "" {
			label = "all"
		}
		out = append(out, outcomeSeg{Key: k, Label: label, Active: k == active})
	}
	return out
}
