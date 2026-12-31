package console

// The Labs screen surfaces the research labs (the lab_open / trial_record /
// trial_query surface): the rail lists each lab -- a stable label for a line
// of investigation -- with its outcome tallies and, under it, its trials; the
// reader beside it shows one lab, or one trial (trials.go). A lab is not a
// stored entity, only the label its trials carry, so everything here is an
// aggregation over the trials table and there is nothing to write.
//
// It was two screens over the same rows until plan:console-next S8. A lab's
// page is /console/labs/{name}, a trial's /console/trials/{id}, both this
// screen; /console/trials opens it with its filters (?lab=, ?outcome=), and
// answers a client that asks for JSON as it always did.

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/arctop/seamless/internal/store"
)

// labsPath is the screen's address.
const labsPath = "/console/labs"

// labTrialLimit caps the trial history a lab reader lists; the count of the
// rest renders alongside.
const labTrialLimit = 100

// labRow is a display projection of one lab's summary.
type labRow struct {
	Lab          string    `json:"lab"`
	Goal         string    `json:"goal,omitempty"` // what it investigates, "" when no trial says
	Trials       int       `json:"trials"`
	Pass         int       `json:"pass"`
	Fail         int       `json:"fail"`
	Partial      int       `json:"partial"`
	Inconclusive int       `json:"inconclusive"`
	Other        int       `json:"other"` // free-form or empty outcomes
	Projects     []string  `json:"projects"`
	Sessions     int       `json:"sessions"`
	First        time.Time `json:"first"`
	Last         time.Time `json:"last"`
}

// labsData is the payload for the Labs screen. JSON callers get the lean lab
// list; the rest draws the page.
type labsData struct {
	Rows      []labRow `json:"labs"`
	Count     int      `json:"count"`
	TrialsSum int      `json:"trials"`
	// Rail is each lab with the trials of it that match the filters (Trials'
	// Lab and Outcome), the most recently active lab first.
	Rail   []labRailGroup `json:"-"`
	Trials trialsData     `json:"-"`
	// Selected is the lab open in the reader, or Trial the trial: the one the
	// address names, else the most recently active lab, or the newest trial a
	// filter matches. AutoURL is the address of one the page chose itself,
	// which the client pins, so a live refresh keeps it.
	Selected *labDetailData   `json:"-"`
	Trial    *trialDetailData `json:"-"`
	AutoURL  string           `json:"-"`
}

// labRailGroup is one lab in the rail.
type labRailGroup struct {
	Lab    labRow
	Trials []trialRow
	// More is how many of its matching trials the rail leaves out.
	More int
}

// SelectedLab and SelectedTrial name what the reader shows, for the rail.
func (d labsData) SelectedLab() string {
	if d.Selected == nil {
		return ""
	}
	return d.Selected.Row.Lab
}

// SelectedTrial is the id of the trial in the reader, "" when it shows a lab.
func (d labsData) SelectedTrial() string {
	if d.Trial == nil {
		return ""
	}
	return d.Trial.ID
}

// LabHref is a lab's page with the rail's filters kept.
func (d labsData) LabHref(lab string) string { return labPath(lab) + d.Trials.QS }

// TrialHref is a trial's page with the rail's filters kept.
func (d labsData) TrialHref(id string) string { return trialsPath + "/" + id + d.Trials.QS }

// OutcomeHref is the list narrowed to one outcome ("" for all), keeping the
// lab filter.
func (d labsData) OutcomeHref(outcome string) string {
	return labsPath + trialsQS(d.Trials.Lab, outcome)
}

// labTrialRef is a compact pointer to one of a lab's trials, for the reader's
// history list.
type labTrialRef struct {
	ID      string    `json:"id"`
	Title   string    `json:"title"`
	Outcome string    `json:"outcome,omitempty"`
	Project string    `json:"project,omitempty"`
	Account string    `json:"account,omitempty"` // restricted account that recorded it ("" = owner)
	Created time.Time `json:"created"`
}

// labDetailData is the single-lab payload: the summary row plus its trial
// history, newest first, capped at labTrialLimit.
type labDetailData struct {
	Row    labRow        `json:"lab"`
	Trials []labTrialRef `json:"trials"`
	More   int           `json:"more"` // trials beyond the cap
}

func toLabRow(l store.LabSummary) labRow {
	return labRow{
		Lab: l.Lab, Goal: l.Goal, Trials: l.Trials,
		Pass: l.Pass, Fail: l.Fail, Partial: l.Partial,
		Inconclusive: l.Inconclusive, Other: l.Other,
		Projects: l.Projects, Sessions: l.Sessions,
		First: l.FirstAt, Last: l.LastAt,
	}
}

// labsPage assembles the lab list, most recently active first.
func (s *Service) labsPage(ctx context.Context) (labsData, error) {
	labs, err := store.ListLabs(ctx, s.db(ctx))
	if err != nil {
		return labsData{}, err
	}
	data := labsData{Rows: make([]labRow, 0, len(labs)), Count: len(labs)}
	for _, l := range labs {
		data.Rows = append(data.Rows, toLabRow(l))
		data.TrialsSum += l.Trials
	}
	return data, nil
}

// labsRail joins the labs with their trials: every lab while no filter is on
// (a lab whose trials are all past the rail's cap still has its row), else the
// labs with a match.
func labsRail(labs []labRow, trials trialsData) []labRailGroup {
	of := make(map[string][]trialRow, len(trials.Groups))
	for _, g := range trials.Groups {
		of[g.Lab] = g.Trials
	}
	filtered := trials.Lab != "" || trials.Outcome != ""
	var out []labRailGroup
	for _, lab := range labs {
		rows := of[lab.Lab]
		if filtered && len(rows) == 0 {
			continue
		}
		g := labRailGroup{Lab: lab, Trials: rows}
		if trials.Outcome == "" {
			g.More = lab.Trials - len(rows)
		}
		out = append(out, g)
	}
	return out
}

// labsScreen assembles the page around what the reader shows.
func (s *Service) labsScreen(ctx context.Context, lab, outcome string) (labsData, error) {
	data, err := s.labsPage(ctx)
	if err != nil {
		return labsData{}, err
	}
	if data.Trials, err = s.trialsPage(ctx, lab, outcome); err != nil {
		return labsData{}, err
	}
	data.Rail = labsRail(data.Rows, data.Trials)
	return data, nil
}

// labsList is GET /console/labs: the page opens on the most recently active
// lab, on the lab ?lab= names, or on the newest trial of an outcome.
func (s *Service) labsList(w http.ResponseWriter, r *http.Request) {
	ctx, q := r.Context(), r.URL.Query()
	if wantsJSON(r) {
		data, err := s.labsPage(ctx)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, data)
		return
	}
	data, err := s.labsScreen(ctx, q.Get("lab"), q.Get("outcome"))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	switch {
	case len(data.Rail) == 0:
	case data.Trials.Outcome != "":
		newest := data.Trials.Groups[0].Trials[0].ID
		d, found, err := s.trialDetailByID(ctx, newest)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		if found {
			data.Trial, data.AutoURL = &d, data.TrialHref(newest)
		}
	default:
		name := data.Rail[0].Lab.Lab
		d, found, err := s.labDetailByName(ctx, name)
		if err != nil {
			s.serverError(w, r, err)
			return
		}
		if found {
			data.Selected, data.AutoURL = &d, data.LabHref(name)
		}
	}
	s.render(w, r, "labs", pageData{Title: "Labs", Active: "labs", Data: data})
}

// labDetailByName assembles a lab's detail payload: its summary row and its
// trial history. found=false means no trial carries the lab label.
func (s *Service) labDetailByName(ctx context.Context, name string) (labDetailData, bool, error) {
	labs, err := store.ListLabs(ctx, s.db(ctx))
	if err != nil {
		return labDetailData{}, false, err
	}
	var d labDetailData
	found := false
	for _, l := range labs {
		if l.Lab == name {
			d.Row = toLabRow(l)
			found = true
			break
		}
	}
	if !found {
		return labDetailData{}, false, nil
	}
	trials, err := store.QueryTrials(ctx, s.db(ctx), store.TrialFilter{Lab: name, Limit: labTrialLimit})
	if err != nil {
		return labDetailData{}, false, err
	}
	for _, tr := range trials {
		d.Trials = append(d.Trials, labTrialRef{
			ID: tr.ID, Title: tr.Title, Outcome: string(tr.Outcome),
			Project: tr.ProjectSlug, Account: tr.Account, Created: tr.CreatedAt,
		})
	}
	if d.Row.Trials > len(d.Trials) {
		d.More = d.Row.Trials - len(d.Trials)
	}
	return d, true, nil
}

func (s *Service) labDetail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	// The {name...} wildcard also matches the bare trailing slash.
	name := r.PathValue("name")
	if name == "" {
		http.Redirect(w, r, labsPath, http.StatusSeeOther)
		return
	}
	d, found, err := s.labDetailByName(ctx, name)
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	if !found {
		s.notFound(w, r, "No lab named "+name+".")
		return
	}
	if wantsJSON(r) {
		writeJSON(w, http.StatusOK, d)
		return
	}
	if r.URL.Query().Get("reader") == "1" {
		s.renderReader(w, r, "labs", "lab-reader", d)
		return
	}
	// Default: the screen with this lab open in the reader, keeping whatever
	// filters the URL carries.
	data, err := s.labsScreen(ctx, r.URL.Query().Get("lab"), r.URL.Query().Get("outcome"))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	data.Selected = &d
	s.render(w, r, "labs", pageData{Title: "Lab " + name, Active: "labs", Data: data})
}

// labPath renders a lab's canonical console path, escaping the free-form lab
// name so it survives as one path segment.
func labPath(lab string) string {
	return labsPath + "/" + url.PathEscape(lab)
}
