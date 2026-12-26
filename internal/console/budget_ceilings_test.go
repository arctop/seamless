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
	budgetShellStylesheetBytes = 812_405
	// The scripts the layout links on every page (nine of them today), page
	// scripts such as the sky's and the orrery's left out.
	budgetShellScriptBytes = 247_554
	// The scripts the layout carries inline: sent again with every document,
	// and never cached.
	budgetShellInlineScriptBytes = 18_311
	// Every .css file under static/.
	budgetStylesheetBytes = 812_405
	// Every .js file under static/, the service worker and the page scripts
	// included.
	budgetScriptBytes = 474_031
	// The font files under static/ (.woff2, .woff, .ttf, .otf). They have a
	// ceiling of their own and count in no other: a face is fetched once,
	// when text first uses it, and a third of a megabyte that never changes
	// would hide the stylesheet's and the scripts' growth.
	budgetFontBytes = 358_772
	// Everything else under static/: the favicon, a license text.
	budgetOtherStaticBytes = 1_155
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
	{"the bare shell", budgetBareShell, 49_985, 462, 49_987, 462},
	{"overview", "/console/", 190_890, 1_870, 743_097, 5_033},
	{"now", "/console/now", 127_839, 1_333, 130_231, 1_368},
	{"plans", "/console/plans", 134_362, 1_404, 211_391, 2_214},
	{"tasks", "/console/tasks", 102_638, 1_050, 130_313, 1_342},
	{"a task", "/console/tasks/{task}", 54_587, 510, 54_589, 510},
	{"projects", "/console/projects", 144_566, 1_802, 167_811, 2_080},
	{"a project", "/console/projects/{project}", 126_667, 1_337, 155_052, 1_708},
	{"sessions, all time", "/console/sessions?w=all", 530_170, 6_252, 533_587, 6_332},
	{"memories", "/console/memories", 104_959, 1_143, 121_331, 1_307},
	{"notes", "/console/notes", 96_429, 1_070, 114_520, 1_259},
	{"search", "/console/search?q=deploy", 68_068, 682, 239_737, 2_713},
	{"retrieval", "/console/retrieval", 86_129, 1_098, 175_917, 2_568},
	{"gardener", "/console/gardener", 61_862, 623, 61_864, 623},
	{"mishaps", "/console/mishaps", 79_650, 959, 276_763, 3_926},
	{"diary", "/console/diary?day={day}", 136_865, 1_708, 210_255, 2_807},
	{"board", "/console/board", 124_451, 1_673, 171_278, 2_408},
	{"locks", "/console/locks", 50_557, 471, 50_559, 471},
	{"system", "/console/system", 76_842, 651, 76_855, 651},
	{"settings", "/console/settings", 87_539, 724, 87_541, 724},
}

// Type size (TestBudgetTypeSizes).
const (
	// budgetTypeFloorPx is the smallest size new text is set at: the
	// --text-xs token. Nothing new goes under it.
	budgetTypeFloorPx = 12
	// Declarations that write a size out (10px, 0.92em, a clamp) instead of
	// taking one from the type scale, the font shorthand's included.
	budgetFontSizeLiterals = 131
	// Font sizes set anywhere but the stylesheet: a template's style
	// attribute, a script. None, so the floor has one place to hold.
	budgetFontSizesOutsideStylesheet = 0
)

// budgetSmallType is the text under the floor that was there before the floor
// was: each size as the stylesheet writes it, and how many declarations set
// it (font-size and the font shorthand). A count only goes down, and the
// table takes no new row. The --text-2xs token (11px) is one of them: it is
// the console's most used size after --text-xs, and the type step moves its
// uses up the scale.
var budgetSmallType = map[string]int{
	"10.5px":          10,
	"10px":            30,
	"11.5px":          2,
	"11px":            10,
	"6.5px":           1,
	"8.5px":           2,
	"9.5px":           3,
	"9px":             21,
	"var(--text-2xs)": 344,
}

// Color (TestBudgetColorMix): color-mix() outside the token definitions, which
// are the custom properties the root and the themes define. A rule takes a
// color token; a mix that is needed is defined once, as a token on :root.
const (
	// How many different color-mix() expressions the rules write.
	budgetColorMixExpressions = 390
	// How many times the rules write one.
	budgetColorMixUses = 637
)

// budgetMotionLoops is the motion allowlist
// (TestMotion_NothingLoopsUnlessItSaysWhy): each rule that may animate without
// end, by its selector, and why. An idle console draws nothing, so a loop is
// an exception, and this list only shrinks: it takes no new entry
// (TestBudgetMotionLoopsOnlyShrink holds its length to budgetMotionLoopCount).
var budgetMotionLoops = map[string]string{
	// Loading indicators: they run only while something is in flight.
	`body:has(.main[aria-busy="true"]) .nav-progress`: "a page load is in flight",
	`.cmdk.loading .cmdk-input-row svg`:               "the palette is waiting on a search",
	// Other screens' ambient loops, older than this rule. Each should become
	// event-driven motion the way the Overview's did; none is on every page.
	`.step.doing .dot`:    "project detail: the plan step in progress",
	`.mom-cal-ember .ico`: "sessions: the momentum streak ember",
	`.mom-cal-cell.today`: "sessions: today's momentum cell",
	`.now-hot.on .ico`:    "now: the hot agent's icon",
	`.area-head-halo`:     "project detail and retrieval: the area chart's newest point",
	`.sess-state.live`:    "sessions: a live session's heartbeat",
	`.ix-empty::after`:    "interactions: the empty stream listening",
	`.ls-star`:            "login: the observatory's stars",
	`.login-sky-svg`:      "login: the observatory's drift",
	`.now-agent[data-fresh="hot"]::before, .now-agent[data-fresh="warm"]::before`: "now: light orbiting an agent mid-flight",
	`.ix-empty .empty-ico::before, .ix-empty .empty-ico::after`:                   "interactions: the empty stream listening",
}

// budgetMotionLoopCount is how many entries budgetMotionLoops has. It is
// written out so that an entry added to the list is a number raised here,
// which a review sees: it only goes down, as the loops become motion that
// plays once or answers an event.
const budgetMotionLoopCount = 13
