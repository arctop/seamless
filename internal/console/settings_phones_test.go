package console

import (
	"encoding/json"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/arctop/seamless/internal/config"
	"github.com/arctop/seamless/internal/retrieve"
	"github.com/arctop/seamless/internal/store"
	"github.com/arctop/seamless/internal/store/storetest"
)

// phonesRowConsole is a console whose file asks for phones or does not, with
// why they did not start.
func phonesRowConsole(t *testing.T, asked bool, whyOff string) (*Service, *http.ServeMux) {
	t.Helper()
	db, err := storetest.OpenFresh(t, filepath.Join(t.TempDir(), "seam.db"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	svc, err := New(Config{DB: db, APIKey: testKey, Retrieve: retrieve.New(db, nil, config.Defaults().Budgets, nil),
		Features: config.Features{Phones: asked}, PhonesWhyOff: whyOff})
	require.NoError(t, err)
	mux := http.NewServeMux()
	svc.Register(mux)
	return svc, mux
}

// phonesRowOf cuts the phones row out of the Features section.
func phonesRowOf(t *testing.T, mux *http.ServeMux) string {
	t.Helper()
	sec := fsSection(t, getHTMLBody(t, mux, "/console/settings?s=features"))
	row := regexp.MustCompile(`(?s)<div class="feature-row" data-feature="phones".*?</a></span>\s*</div>`).FindString(sec)
	require.NotEmpty(t, row, "the phones row")
	return row
}

// Settings > Features shows phones on every server: how they stand, that the
// config file alone turns them on, and the way on from there. Never a switch.
func TestPhonesRow_SaysHowPhonesStandAndHasNoSwitch(t *testing.T) {
	for name, tc := range map[string]struct {
		asked       bool
		whyOff      string
		state, says string
		href        string
	}{
		"off":           {false, "", "off", "so only the server&#39;s config file or its environment turns it on.", "/console/help/guides/your-phone"},
		"on":            {true, "", "on", "Turned on in the server&#39;s config file or its environment", "/console/devices"},
		"did not start": {true, "set tls.cert_file", "stopped", "asks for it, but it did not start: set tls.cert_file.", "/console/help/guides/your-phone"},
	} {
		t.Run(name, func(t *testing.T) {
			_, mux := phonesRowConsole(t, tc.asked, tc.whyOff)
			row := phonesRowOf(t, mux)
			require.Contains(t, row, `data-phones-state="`+tc.state+`"`)
			require.Contains(t, row, tc.says)
			require.Contains(t, row, `href="`+tc.href+`"`)
			require.Contains(t, row, string(icon(phonesIcon)))
			for _, control := range []string{"<input", "<button", "<form", "role=\"switch\""} {
				require.NotContains(t, row, control, "phones are not turned on from a page")
			}
			var data struct {
				Phones struct{ State, Why string } `json:"phones"`
			}
			require.NoError(t, json.Unmarshal([]byte(getPeekJSON(t, mux, "/console/settings")), &data))
			require.Equal(t, tc.state, data.Phones.State)
			require.Equal(t, tc.whyOff, data.Phones.Why)
		})
	}
	// The guide the row links is a page of the console's own Help.
	_, mux := phonesRowConsole(t, false, "")
	require.Contains(t, getHTMLBody(t, mux, phonesGuide), "features.phones")
}

// A form that names phones is refused whole, and a stored row that says
// phones: true turns nothing on: the row goes on saying off.
func TestPhonesRow_NoSaveTurnsPhonesOn(t *testing.T) {
	svc, mux := phonesRowConsole(t, false, "")
	rr := postForm(mux, "/console/settings/features", url.Values{"feature_diary": {"1"}, "feature_phones": {"1"}}.Encode())
	require.Equal(t, http.StatusSeeOther, rr.Code)
	require.Contains(t, rr.Header().Get("Location"), "error=")
	_, stored, err := store.LiveFeaturesConfig(t.Context(), svc.cfg.DB, config.Features{})
	require.NoError(t, err)
	require.False(t, stored, "nothing was saved, the Diary neither")

	require.NoError(t, store.SetFeaturesConfig(t.Context(), svc.cfg.DB, config.Features{Diary: true, Phones: true}))
	require.Contains(t, phonesRowOf(t, mux), `data-phones-state="off"`)
}
