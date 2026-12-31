package console

// Every ceiling and every allowlist of the console's budgets, and nothing
// else: the tests that hold them are in budget_test.go, budget_pages_test.go
// and motion_test.go.
//
// A ceiling starts at what was measured and only goes down.
//
//   - To lower one: make the thing smaller, run the report, and paste the
//     line it prints over the line here.
//
//     BUDGET_REPORT=1 go test -run TestBudget -count=1 -v ./internal/console/
//
//   - To raise one, which a step does only when it must: move the number here
//     in the same commit as the growth, and name the amount and the reason in
//     that commit's message, so the owner's review sees the increase. A
//     ceiling is never raised to make a red test green in a commit that says
//     nothing about it.
//
// Measured on the tree that carries the first eleven steps of plan:console-next
// (G1, G2, G6, H1 to H4, P1, S7, L1), which this file lands on top of. At
// 4ad693c1 (2026-12-22), before them, the stylesheet was 802,330 bytes, the
// scripts every page loads 224,462, the layout's inline scripts 17,586, and
// there were no font files: those steps added 10,075, 23,092, 725 and 358,772.

// budgetStaleDivisor says when a ceiling is stale: when what it holds has
// fallen under it by more than one part in this many (50: two percent). A
// stale ceiling fails, so the room a step makes is taken away with it. Small
// counts have no room at all (30/50 is 0): they are held exactly.
const budgetStaleDivisor = 50

// Static weight (TestBudgetStaticWeight), in bytes as the files are stored,
// uncompressed.
const (
	// The stylesheets the layout links, so every page loads them before it
	// can paint. One file today; a stylesheet per screen would leave the
	// core's share here.
	budgetShellStylesheetBytes = 547_857
	// The scripts the layout links on every page (nine of them today), page
	// scripts such as the sky's and the orrery's left out.
	budgetShellScriptBytes = 361_288
	// The scripts the layout carries inline: sent again with every document,
	// and never cached.
	budgetShellInlineScriptBytes = 493
	// Every .css file under static/.
	budgetStylesheetBytes = 897_971
	// Every .js file under static/, the service worker and the page scripts
	// included.
	budgetScriptBytes = 806_742
	// The font files under static/ (.woff2, .woff, .ttf, .otf). They have a
	// ceiling of their own and count in no other: a face is fetched once,
	// when text first uses it, and a third of a megabyte that never changes
	// would hide the stylesheet's and the scripts' growth.
	budgetFontBytes = 358_772
	// Everything else under static/: the favicon, a license text.
	budgetOtherStaticBytes = 22_437
)

// The pages (TestBudgetPages). Each row is a screen's first response as
// measured on the two fixtures: bytes of HTML and elements, on the review
// fixture (held by every run) and at the owner's scale (BUDGET_FIXTURE=scale,
// run by hand; budget_pages_test.go says when).
const (
	// budgetPageDriftPct is the room a page has over its recorded measure. A
	// fixture is anchored at the moment it is seeded, so the same page comes
	// out a little different with the clock: which local day a session falls
	// on, which weekday the fixture's history starts on. Measured on the
	// review fixture over 27 time zones an hour apart and over the seven
	// weekdays, every page but the Diary and the Sessions list stayed within
	// 1.9% (Retrieval 1.9%, Mishaps 1.5%, the rest under 1%). It is not room
	// to grow into: a step that grows a page records the new measure. A
	// record is stale, and must be lowered, when its page comes out more
	// than twice the drift under it.
	budgetPageDriftPct = 5
	// budgetBareShell is the path of the page that is the shell and nothing
	// else: the not-found page (a 404; every other row answers 200).
	budgetBareShell = "/console/budget-no-such-page"
)

// budgetPageDrift is the drift of the pages the clock moves more than
// budgetPageDriftPct. The Diary's row is already the mean of its last
// fourteen days (budgetDays says why), and still moved 3.2% over the
// weekdays and time zones.
var budgetPageDrift = map[string]int{
	"diary": 8,
}

// budgetPages: name, path, review bytes, review elements, scale bytes, scale
// elements. In a path, {task} is a task of the fixture and {project} its
// busiest project; a path that names {day} is measured on each of the last
// fourteen days, and its row is their mean.
//
// The Sessions row is the all-time view, not the page's default. The default
// view lists the last 24 hours, and the fixture's history has sessions at
// fixed hours of the UTC day (demokit's seeder), so what that window holds
// turns on the hour the test runs at: 40 to 54 rows over a week, measured
// every two hours with the seeder's clock moved, which is 14% of the page
// and far past any drift. A row recorded at 23:00 UTC failed on the same
// tree from 00:30 to about 16:00 UTC. The all-time view lists the cap's 200
// rows at any hour.
//
// Retrieval's charts are the all-time view for the same reason. Their default
// is the last 24 hours too, and over a week of clock times, three hours
// apart, that page moved 9.1% in elements and was over its ceiling at 11 of
// 56. All time moved 3.8%.
var budgetPages = []budgetPage{
	{"the bare shell", budgetBareShell, 22_658, 296, 22_660, 296},
	{"home", "/console/", 50_766, 651, 50_974, 655},
	{"the Knowledge sky", "/console/sky", 43_208, 564, 55_104, 678},
	{"now", "/console/now", 98_121, 1_269, 101_529, 1_303},
	{"plans", "/console/plans", 62_324, 817, 96_303, 1_241},
	{"tasks", "/console/tasks", 73_404, 898, 79_087, 998},
	{"a task", "/console/tasks/{task}", 27_135, 350, 27_137, 350},
	{"projects", "/console/projects", 67_184, 980, 81_827, 1_187},
	{"a project", "/console/projects/{project}", 96_414, 1_218, 124_891, 1_557},
	{"sessions, all time", "/console/sessions?w=all", 144_350, 1_862, 150_858, 1_947},
	{"memories", "/console/memories", 87_696, 1_160, 102_232, 1_317},
	{"notes", "/console/notes", 75_525, 962, 94_874, 1_202},
	{"search", "/console/search?q=deploy", 33_719, 441, 119_302, 1_625},
	{"Review with Retrieval's charts", "/console/gardener?charts=1&w=all", 83_366, 1_292, 198_685, 3_192},
	{"gardener", "/console/gardener", 33_695, 448, 33_713, 448},
	{"mishaps", "/console/mishaps", 50_356, 777, 156_261, 2_481},
	{"diary", "/console/diary?day={day}", 102_416, 1_405, 137_475, 1_941},
	{"board", "/console/board", 84_922, 1_358, 135_437, 2_151},
	{"locks", "/console/locks", 24_826, 324, 24_828, 324},
	{"system", "/console/system", 65_704, 1_065, 65_687, 1_065},
	{"settings", "/console/settings", 46_488, 572, 46_490, 572},
}

// Type size (TestBudgetTypeSizes).
const (
	// budgetTypeFloorPx is the smallest size text is set at: the --text-xs
	// token. Nothing goes under it.
	budgetTypeFloorPx = 12
	// Declarations that write a size out (10px, 0.92em, a clamp) instead of
	// taking one from the type scale, the font shorthand's included. None: the
	// scale's eight sizes are the only ones (type_test.go).
	budgetFontSizeLiterals = 0
	// Font sizes set anywhere but the stylesheet: a template's style
	// attribute, a script. None, so the floor has one place to hold.
	budgetFontSizesOutsideStylesheet = 0
)

// budgetSmallType is the text allowed under the floor: each size as the
// stylesheet writes it, and how many declarations set it (font-size and the
// font shorthand). It is empty since the type step moved the last 417 of them
// to the floor or above, and it takes no new row. A drawing's own scale can
// still shrink its lettering; TestType_DrawingsKeepTheirLettering holds the
// two that did.
var budgetSmallType = map[string]int{}

// Color (TestBudgetColorMix): color-mix() outside the token definitions, which
// are the custom properties the root and the themes define. A rule takes a
// color token; a mix that is needed is defined once, as a token on :root.
const (
	// How many different color-mix() expressions the rules write.
	budgetColorMixExpressions = 292
	// How many times the rules write one.
	budgetColorMixUses = 488
)

// budgetMotionLoops is the motion allowlist
// (TestMotion_NothingLoopsUnlessItSaysWhy): each rule that may animate without
// end, by its selector, and why. It is empty since plan:console-next G10: what
// a loop used to say (a live session, the step in progress, a hot agent,
// today's cell, a page in flight) is a still mark now, a ring for an event, or
// a bar that fills once and holds. An idle console draws nothing, so the list
// takes no new entry (TestBudgetMotionLoopsOnlyShrink holds its length to
// budgetMotionLoopCount).
var budgetMotionLoops = map[string]string{}

// budgetMotionLoopCount is how many entries budgetMotionLoops has. It is
// written out so that an entry added to the list is a number raised here,
// which a review sees: it only goes down, and it is down.
const budgetMotionLoopCount = 0
