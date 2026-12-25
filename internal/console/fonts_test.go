package console

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The console's typefaces are files of the binary (static.go): the faces
// under static/fonts/, the @font-face rules at the head of console.css that
// name them, and the two preloads in the layout's head. These tests hold the
// three to one another, so a face is fetched once, kept for good, and never
// asked of another host.

// fontsFile is what one embedded face carries, read from the file itself on
// 2026-12-25: its fvar table for a variable face, its OS/2 weight for a
// static one. A WOFF2 file is Brotli-compressed, which the standard library
// does not read, so the facts are written out here and tied to the file's
// digest: a replaced file fails until someone reads the new one.
type fontsFile struct {
	sha256 string
	axes   map[string][2]float64 // a variable face's axes: tag -> min, max
	weight float64               // a static face's one weight
}

var (
	fontsFraunces = map[string][2]float64{"opsz": {9, 144}, "wght": {100, 900}, "SOFT": {0, 100}}
	fontsFiles    = map[string]fontsFile{
		"fonts/fraunces.woff2":                 {sha256: "ae1d21f0a3120a56e7b163af66f709b58f140d024c0ac4f0a362662c7692a738", axes: fontsFraunces},
		"fonts/fraunces-italic.woff2":          {sha256: "109c501a32c8040ea4603e3234c85b297cb24e5506b2e2f42bda30f809f55fad", axes: fontsFraunces},
		"fonts/instrument-sans.woff2":          {sha256: "19f8ec3200550a11859c7e52d7378354bf71bc6dd0441fdde79b9a660513f5e4", axes: map[string][2]float64{"wdth": {75, 100}, "wght": {400, 700}}},
		"fonts/ibm-plex-mono-400.woff2":        {sha256: "c36f509c0a8f9f85f29cb44bc8701d8a9e0b14c499e77a884f789ead7093a7ac", weight: 400},
		"fonts/ibm-plex-mono-400-italic.woff2": {sha256: "2665f5fbbb334780fa135c7f1dc6e2459061a2d6d44c32b7c1fdbc34cde65ede", weight: 400},
		"fonts/ibm-plex-mono-500.woff2":        {sha256: "a76f53ca6612e7b3828eec2311098675b7f9849ae4169a8bcef6302aec02a6c0", weight: 500},
	}
)

// fontsNotice is the license notice that travels with the faces.
const fontsNotice = "fonts/OFL-NOTICE.txt"

// fontsFace is one @font-face rule of the stylesheet.
type fontsFace struct {
	family, style, display string
	low, high              float64 // the font-weight range
	file                   string  // the static file its src names
	link                   string  // the URL its src names
}

var (
	fontsFaceRe = regexp.MustCompile(`(?s)@font-face\s*\{(.*?)\}`)
	fontsSrcRe  = regexp.MustCompile(`^url\("(/console/static/(fonts/[a-z0-9-]+\.woff2)\?v=[0-9a-f]{64})"\) format\("woff2"\)$`)
	// fontsStackRe finds the family that leads a --font-* stack.
	fontsStackRe = regexp.MustCompile(`(?m)^\s*--font-[a-z]+:\s*"([^"]+)"`)
	// fontsVariationRe finds a font-variation-settings value, and
	// fontsAxisRe one axis setting in it.
	fontsVariationRe = regexp.MustCompile(`font-variation-settings:\s*([^;}]+)`)
	fontsAxisRe      = regexp.MustCompile(`^"([A-Za-z]{4})" (-?[0-9.]+)$`)
	// fontsPreloadRe finds a preload of a font.
	fontsPreloadRe = regexp.MustCompile(`<link rel="preload"[^>]*\bas="font"[^>]*>`)
)

// fontsFaces reads the stylesheet's @font-face rules.
func fontsFaces(t *testing.T, css string) []fontsFace {
	t.Helper()
	var out []fontsFace
	for _, m := range fontsFaceRe.FindAllStringSubmatch(css, -1) {
		d := map[string]string{}
		for _, decl := range strings.Split(m[1], ";") {
			if k, v, ok := strings.Cut(decl, ":"); ok {
				d[strings.TrimSpace(k)] = strings.TrimSpace(v)
			}
		}
		src := fontsSrcRe.FindStringSubmatch(d["src"])
		require.NotNil(t, src, "an @font-face names one file of static/fonts/ by its version, as url(\"/console/static/fonts/<file>.woff2?v=<sha256>\") format(\"woff2\"): %s", d["src"])
		f := fontsFace{family: strings.Trim(d["font-family"], `"`), style: d["font-style"], display: d["font-display"], link: src[1], file: src[2]}
		lo, hi, ranged := strings.Cut(d["font-weight"], " ")
		if !ranged {
			hi = lo
		}
		var err error
		f.low, err = strconv.ParseFloat(lo, 64)
		require.NoError(t, err, "%s: font-weight %q", f.file, d["font-weight"])
		f.high, err = strconv.ParseFloat(hi, 64)
		require.NoError(t, err, "%s: font-weight %q", f.file, d["font-weight"])
		out = append(out, f)
	}
	return out
}

// Every file under static/fonts/ is in the static set, so it is embedded,
// routed and versioned like the stylesheet (static_cache_test.go holds that
// for every file of the set), and the set names no face that is not there.
// Each face is a WOFF2 file, and the notice names the families it covers.
func TestFonts_EveryFileIsInTheBinary(t *testing.T) {
	entries, err := os.ReadDir("static/fonts")
	require.NoError(t, err)
	var onDisk, inSet []string
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") {
			onDisk = append(onDisk, "fonts/"+e.Name())
		}
	}
	for name := range staticFiles {
		if strings.HasPrefix(name, "fonts/") {
			inSet = append(inSet, name)
		}
	}
	slices.Sort(onDisk)
	slices.Sort(inSet)
	require.Equal(t, onDisk, inSet, "a file under static/fonts/ is served, and nothing else is served from there")

	families := map[string]bool{}
	for _, f := range fontsFaces(t, string(consoleCSS)) {
		families[f.family] = true
	}
	notice := string(staticFiles[fontsNotice].body)
	require.Equal(t, textType, staticFiles[fontsNotice].contentType)
	require.Contains(t, notice, "SIL Open Font License 1.1")
	for _, name := range inSet {
		if name == fontsNotice {
			continue
		}
		f := staticFiles[name]
		require.Equal(t, ".woff2", path.Ext(name), "%s: a face is a WOFF2 file", name)
		require.Equal(t, woff2Type, f.contentType, name)
		require.True(t, strings.HasPrefix(string(f.body), "wOF2"), "%s is not a WOFF2 file", name)
		read, ok := fontsFiles[name]
		require.True(t, ok, "%s: read the new file's axes and weight into fontsFiles", name)
		require.Equal(t, read.sha256, f.version, "%s was replaced: read its fvar table again and update fontsFiles, then the stylesheet's link", name)
	}
	require.Len(t, fontsFiles, len(inSet)-1, "fontsFiles lists a face that is gone")
	for family := range families {
		require.Contains(t, notice, family, "the license notice names every family the console serves")
	}
}

// The stylesheet declares every face, and only those: one @font-face per
// file, named by the link the file is kept under for good, with
// font-display: swap so text shows in the fallback until the face arrives.
// It imports nothing. The family that leads each stack has an upright face,
// and its faces reach weight 600, so no browser has to thicken one on its
// own: where a file is missing (IBM Plex Mono 600) a lighter one stands in.
func TestFonts_TheStylesheetNamesEachFaceByItsVersion(t *testing.T) {
	css := string(consoleCSS)
	require.NotContains(t, css, "@import", "the stylesheet imports nothing: an import is fetched before anything paints")

	faces := fontsFaces(t, css)
	declared := map[string]int{}
	upright := map[string]bool{}
	reach := map[string]float64{}
	for _, f := range faces {
		want, err := staticFiles.url(f.file)
		require.NoError(t, err, "an @font-face names a file the console does not serve")
		require.Equal(t, want, f.link, "%s is linked by another version than the file's: the browser would ask again on every load and fetch the preloaded face twice", f.file)
		require.Equal(t, "swap", f.display, f.file)
		require.Contains(t, []string{"normal", "italic"}, f.style, f.file)
		require.LessOrEqual(t, f.low, f.high, f.file)
		declared[f.file]++
		if f.style == "normal" {
			upright[f.family] = true
			reach[f.family] = max(reach[f.family], f.high)
		}

		// The declared weights are ones the file can draw.
		read := fontsFiles[f.file]
		if wght, variable := read.axes["wght"]; variable {
			require.GreaterOrEqual(t, f.low, wght[0], "%s: its weight axis starts at %v", f.file, wght[0])
			require.LessOrEqual(t, f.high, wght[1], "%s: its weight axis ends at %v", f.file, wght[1])
		} else {
			require.InDelta(t, read.weight, f.low, 0, "%s is one weight, %v", f.file, read.weight)
		}
	}
	for name := range fontsFiles {
		require.Equal(t, 1, declared[name], "%s is declared by one @font-face", name)
	}

	stacks := fontsStackRe.FindAllStringSubmatch(css, -1)
	require.NotEmpty(t, stacks)
	leading := map[string]bool{}
	for _, m := range stacks {
		leading[m[1]] = true
		require.True(t, upright[m[1]], "%s leads a stack and has no upright face in the binary", m[1])
		require.GreaterOrEqual(t, reach[m[1]], 600.0, "%s: no face reaches weight 600, so a browser would thicken one artificially", m[1])
	}
	for family := range upright {
		require.True(t, leading[family], "%s is declared and leads no stack", family)
	}
}

// The stylesheet sets only axes an embedded face carries, inside the axis's
// range: the Fraunces files carry opsz and SOFT, which the titles use.
func TestFonts_TheStylesheetAsksOnlyForAxesTheFilesCarry(t *testing.T) {
	carried := map[string][2]float64{}
	for _, f := range fontsFiles {
		for tag, r := range f.axes {
			if have, ok := carried[tag]; ok {
				r = [2]float64{min(have[0], r[0]), max(have[1], r[1])}
			}
			carried[tag] = r
		}
	}
	settings := fontsVariationRe.FindAllStringSubmatch(string(consoleCSS), -1)
	require.NotEmpty(t, settings, "the titles set Fraunces's optical size and softness")
	used := map[string]bool{}
	for _, m := range settings {
		value := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(m[1]), "!important"))
		if slices.Contains([]string{"normal", "inherit", "initial", "unset", "revert"}, value) {
			continue // no axis named
		}
		for _, part := range strings.Split(value, ",") {
			axis := fontsAxisRe.FindStringSubmatch(strings.TrimSpace(part))
			require.NotNil(t, axis, "font-variation-settings: %s", m[1])
			r, ok := carried[axis[1]]
			require.True(t, ok, "font-variation-settings names the axis %q, which no embedded face carries", axis[1])
			v, err := strconv.ParseFloat(axis[2], 64)
			require.NoError(t, err)
			require.True(t, v >= r[0] && v <= r[1], "%q %v is outside the axis, %v to %v", axis[1], v, r[0], r[1])
			used[axis[1]] = true
		}
	}
	for _, tag := range []string{"opsz", "SOFT"} {
		require.True(t, used[tag], tag)
		for _, name := range []string{"fonts/fraunces.woff2", "fonts/fraunces-italic.woff2"} {
			require.Contains(t, fontsFiles[name].axes, tag, "%s carries the axis the titles set", name)
		}
	}
}

// A page preloads the two faces it shows above the fold, Instrument Sans and
// Fraunces, and no other. Each preload is a font fetch (as, type and
// crossorigin, which is how a browser asks for a font) of the very URL the
// stylesheet's @font-face names, so the browser uses the preloaded copy
// instead of fetching the face a second time; and the link is answered
// without a sign-in and kept for good.
func TestFonts_ThePagePreloadsTheTwoFacesAboveTheFold(t *testing.T) {
	_, mux := newConsole(t)
	req := httptest.NewRequest(http.MethodGet, "/console/", nil)
	req.Header.Set("Authorization", "Bearer "+testKey)
	rr := do(mux, req)
	require.Equal(t, http.StatusOK, rr.Code)
	head, _, found := strings.Cut(rr.Body.String(), "</head>")
	require.True(t, found)

	preloads := fontsPreloadRe.FindAllString(head, -1)
	require.Len(t, fontsPreloadRe.FindAllString(rr.Body.String(), -1), len(preloads), "a font is preloaded from the head")
	want := []string{staticLink(t, "fonts/instrument-sans.woff2"), staticLink(t, "fonts/fraunces.woff2")}
	require.Len(t, preloads, len(want))
	sheet := strings.Index(head, `<link rel="stylesheet"`)
	require.GreaterOrEqual(t, sheet, 0)
	for i, link := range preloads {
		require.Equal(t, `<link rel="preload" href="`+want[i]+`" as="font" type="font/woff2" crossorigin>`, link)
		require.Contains(t, string(consoleCSS), `url("`+want[i]+`")`, "the preload and the @font-face name one URL")
		require.Greater(t, strings.Index(head, link), sheet, "the preloads follow the stylesheet")

		got := staticGET(mux, want[i], "")
		require.Equal(t, http.StatusOK, got.Code, "a face is public, like the stylesheet that names it")
		require.Equal(t, immutableCC, got.Header().Get("Cache-Control"))
		require.Equal(t, "font/woff2", got.Header().Get("Content-Type"))
	}
}

// The service worker keeps no cache of its own and leaves every request
// under /console/static/ to the browser, the faces included: the HTTP cache
// keeps them, under the lifetime static.go gives a versioned link. If the
// worker ever gains a cache, decide here whether the faces go into it.
func TestFonts_TheWorkerLeavesThemToTheBrowser(t *testing.T) {
	worker := string(swJS)
	require.Contains(t, worker, "if (url.pathname.indexOf('/console/static/') === 0 || url.pathname === '/console/sw.js') return;")
	require.NotContains(t, worker, "caches.")
	for name := range fontsFiles {
		require.True(t, strings.HasPrefix(staticLink(t, name), "/console/static/"), name)
	}
}
