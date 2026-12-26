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
	budgetShellStylesheetBytes = 801_190
	// The scripts the layout links on every page (nine of them today), page
	// scripts such as the sky's and the orrery's left out.
	budgetShellScriptBytes = 319_900
	// The scripts the layout carries inline: sent again with every document,
	// and never cached.
	budgetShellInlineScriptBytes = 450
	// Every .css file under static/.
	budgetStylesheetBytes = 805_980
	// Every .js file under static/, the service worker and the page scripts
	// included.
	budgetScriptBytes = 697_550
	// The font files under static/ (.woff2, .woff, .ttf, .otf). They have a
	// ceiling of their own and count in no other: a face is fetched once,
	// when text first uses it, and a third of a megabyte that never changes
	// would hide the stylesheet's and the scripts' growth.
	budgetFontBytes = 358_772
	// Everything else under static/: the favicon, a license text.
	budgetOtherStaticBytes = 927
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
var budgetPages = []budgetPage{
	{"the bare shell", budgetBareShell, 32_195, 413, 32_197, 413},
	{"overview", "/console/", 174_162, 1_825, 726_408, 4_987},
	{"now", "/console/now", 108_405, 1_301, 109_905, 1_322},
	{"plans", "/console/plans", 122_196, 1_453, 203_977, 2_310},
	{"tasks", "/console/tasks", 84_714, 994, 113_608, 1_298},
	{"a task", "/console/tasks/{task}", 37_002, 462, 37_004, 462},
	{"projects", "/console/projects", 126_044, 1_758, 149_329, 2_032},
	{"a project", "/console/projects/{project}", 105_819, 1_272, 134_897, 1_611},
	{"sessions, all time", "/console/sessions?w=all", 513_399, 6_210, 516_548, 6_287},
	{"memories", "/console/memories", 88_764, 1_094, 105_496, 1_264},
	{"notes", "/console/notes", 79_610, 1_031, 96_759, 1_210},
	{"search", "/console/search?q=deploy", 50_299, 633, 221_967, 2_664},
	{"retrieval", "/console/retrieval", 69_312, 1_028, 166_672, 2_497},
	{"gardener", "/console/gardener", 41_727, 565, 41_729, 565},
	{"mishaps", "/console/mishaps", 62_602, 922, 259_753, 3_875},
	{"diary", "/console/diary?day={day}", 121_302, 1_679, 197_104, 2_782},
	{"board", "/console/board", 106_690, 1_624, 153_576, 2_361},
	{"locks", "/console/locks", 32_797, 422, 32_799, 422},
	{"system", "/console/system", 63_742, 1_069, 63_754, 1_069},
	{"settings", "/console/settings", 58_752, 698, 58_754, 698},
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
	budgetColorMixExpressions = 317
	// How many times the rules write one.
	budgetColorMixUses = 537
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
