// Package face draws an agent's face: a pixel portrait twelve by twelve, in
// the manner of the townsfolk of a sixteen-bit role-playing game, made from
// one number.
//
// A face is a uint32. Every number is a face (0 is "none": the caller's word
// for a session that has none stored), and the same number is the same face
// for good: TraitsOf reads who it is off the number, Grid draws it, SVG is
// the image a page asks for. Nothing here is random and nothing is stored;
// Pick is how a caller chooses a number for a newcomer that looks unlike the
// ones already in the room.
//
// The art is this package's own. It copies no game's characters: a face is
// put together from parts drawn here (a head, hair or a hat, eyes, a mouth,
// a shirt) in colors listed here.
//
// A leaf: the standard library only.
package face

import (
	"fmt"
	"hash/fnv"
	"strings"
)

// Size is the side of a face, in pixels of its own.
const Size = 12

// Hues is how many tile colors a face is shown on: the console's five
// identity colors. A face names its tile; the page colors it.
const Hues = 5

// Who a face is.
const (
	KindHuman = iota
	KindElf
	KindOrc
	KindRobot
	KindGhost
)

// Traits is what a face is made of, read off its number.
type Traits struct {
	// Hue is the tile it is shown on, 0 to Hues-1.
	Hue int
	// Kind is who it is (Kind*); Skin its tone, among that kind's.
	Kind, Skin int
	// Hair is its hair or what it wears on its head; Tint the hair's color.
	Hair, Tint  int
	Eyes, Mouth int
	// Shirt and Trim are the colors of its shirt and of what it wears: a
	// hat, a band, a frame.
	Shirt, Trim int
	Blush       bool
}

// mix spreads a number's bits (splitmix64's finalizer), so that two numbers
// next to each other are two unrelated faces.
func mix(x uint64) uint64 {
	x += 0x9e3779b97f4a7c15
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	return x ^ (x >> 31)
}

// TraitsOf reads a face's parts off its number. The tile is the number's
// remainder by Hues, so a caller can choose the tile and keep the rest
// (withHue); everything else comes from the rest of the number, mixed.
func TraitsOf(id uint32) Traits {
	t := Traits{Hue: int(id % Hues)}
	h := mix(uint64(id / Hues))
	next := func(n int) int {
		v := int(h % uint64(n))
		h /= uint64(n)
		return v
	}
	// Eleven in sixteen are human; the rest are the other folk of a town.
	switch k := next(16); {
	case k < 11:
		t.Kind = KindHuman
	case k < 13:
		t.Kind = KindElf
	case k == 13:
		t.Kind = KindOrc
	case k == 14:
		t.Kind = KindRobot
	default:
		t.Kind = KindGhost
	}
	t.Skin = next(len(skins[t.Kind]))
	t.Hair = next(len(hairs))
	t.Tint = next(len(tints))
	t.Eyes = eyeOdds[next(len(eyeOdds))]
	t.Mouth = next(len(mouths))
	t.Shirt = next(len(shirts))
	t.Trim = next(len(trims))
	t.Blush = next(4) == 0
	// On a dark skin a pupil alone does not read: it gets its white.
	if t.Kind == KindHuman && t.Skin >= 3 && (t.Eyes == eyesDots || t.Eyes == eyesTall) {
		t.Eyes = eyesWide
	}
	switch t.Kind {
	case KindRobot:
		// A robot has a visor or lamps for eyes, a grille, and an antenna
		// where hair would be.
		t.Hair = hairAntenna
		if t.Eyes%2 == 0 {
			t.Eyes = eyesVisor
		} else {
			t.Eyes = eyesDots
		}
		t.Mouth, t.Blush = mouthGrille, false
	case KindOrc:
		if t.Mouth%2 == 0 {
			t.Mouth = mouthTusks
		}
		t.Blush = false
	case KindGhost:
		t.Eyes, t.Blush = eyesTall, false
	}
	return t
}

// withHue is id with its tile changed to hue and nothing else.
func withHue(id uint32, hue int) uint32 {
	return id/Hues*Hues + uint32(hue)
}

// FromString is the face a name picks by itself: the face of a session that
// has none stored. Never 0.
func FromString(s string) uint32 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(s))
	if id := h.Sum32(); id != 0 {
		return id
	}
	return 1
}

// Distance is how unlike two faces look, 0 for the same parts: what reads
// from across a screen (the tile, the hair and its color) counts for more
// than what reads up close.
func Distance(a, b uint32) int {
	x, y := TraitsOf(a), TraitsOf(b)
	d := 0
	add := func(differs bool, weight int) {
		if differs {
			d += weight
		}
	}
	add(x.Hue != y.Hue, 4)
	add(x.Hair != y.Hair, 3)
	add(x.Tint != y.Tint, 3)
	add(x.Kind != y.Kind, 2)
	add(x.Skin != y.Skin, 2)
	add(x.Shirt != y.Shirt, 1)
	add(x.Eyes != y.Eyes, 1)
	add(x.Mouth != y.Mouth, 1)
	add(x.Trim != y.Trim, 1)
	return d
}

// pickTries is how many candidates Pick weighs.
const pickTries = 48

// Pick chooses a face for a newcomer: on the tile the fewest of taken are on,
// the candidate least like its nearest neighbor among them. rnd answers a
// random number each time it is called. Never 0. With nothing taken it is any
// face.
func Pick(taken []uint32, rnd func() uint32) uint32 {
	var on [Hues]int
	for _, t := range taken {
		on[t%Hues]++
	}
	// The emptiest tiles, and one of them at random.
	least := on[0]
	for _, n := range on {
		least = min(least, n)
	}
	var free []int
	for hue, n := range on {
		if n == least {
			free = append(free, hue)
		}
	}
	hue := free[int(rnd()%uint32(len(free)))]

	var best uint32
	bestFar := -1
	for range pickTries {
		// Half the range, so that changing the tile never overflows.
		c := withHue(rnd()>>1, hue)
		if c == 0 {
			continue
		}
		far := 1 << 30
		for _, t := range taken {
			far = min(far, Distance(c, t))
		}
		if far > bestFar {
			best, bestFar = c, far
		}
	}
	if best == 0 {
		best = withHue(Hues, hue)
	}
	return best
}

// Grid is the face as Size rows of Size palette indices (the slots below);
// 0 is nothing: the tile shows through.
type Grid [Size][Size]uint8

// The palette's slots.
const (
	pNone = iota
	pLine
	pSkin
	pSkinD
	pHair
	pHairL
	pEye
	pWhite
	pMouth
	pShirt
	pShirtD
	pTrim
	pTrimD
	pBlush
	pMetal
	pMetalD
	pSlots
)

// Draw is the face's pixels and the color of each palette slot, as
// "#rrggbb"; slot 0 is "".
func Draw(id uint32) (Grid, [pSlots]string) {
	t := TraitsOf(id)
	var g Grid
	c := canvas{g: &g}

	skin := skins[t.Kind][t.Skin]
	tint := tints[t.Tint]
	shirt := shirts[t.Shirt]
	trim := trims[t.Trim]
	if t.Hair == hairCrown {
		trim = gold
	}
	pal := [pSlots]string{
		pLine: line, pSkin: skin[0], pSkinD: skin[1], pHair: tint[0], pHairL: tint[1],
		pEye: line, pWhite: "#ffffff", pMouth: skin[2], pShirt: shirt[0], pShirtD: shirt[1],
		pTrim: trim[0], pTrimD: trim[1], pBlush: blush, pMetal: steel[0], pMetalD: steel[1],
	}
	if t.Kind == KindRobot {
		pal[pEye] = trim[0]
	}

	// The bust: shoulders, a collar, the neck.
	c.row(11, 2, 9, pShirt)
	c.row(10, 4, 7, pShirt)
	c.row(10, 5, 6, pSkinD)
	c.sym(2, 11, pShirtD)

	// The head, lit from the left: a shade down its right and along the jaw.
	c.row(2, 4, 7, pSkin)
	c.row(3, 3, 8, pSkin)
	for y := 4; y <= 8; y++ {
		c.row(y, 2, 9, pSkin)
	}
	c.row(9, 3, 8, pSkin)
	for y := 5; y <= 8; y++ {
		c.set(9, y, pSkinD)
	}
	c.sym(3, 9, pSkinD)
	c.set(8, 8, pSkinD)
	switch t.Kind {
	case KindElf:
		c.sym(1, 5, pSkin)
		c.sym(1, 6, pSkin)
		c.sym(1, 4, pSkinD)
	case KindRobot:
		c.sym(1, 6, pTrim)
		c.row(9, 3, 8, pSkinD)
	default:
		c.sym(1, 6, pSkin)
	}

	eyes[t.Eyes](c)
	mouths[t.Mouth](c)
	if t.Blush {
		c.sym(3, 7, pBlush)
	}
	hairs[t.Hair](c)
	c.outline()
	return g, pal
}

// canvas draws on a grid.
type canvas struct{ g *Grid }

func (c canvas) set(x, y int, p uint8) {
	if x >= 0 && x < Size && y >= 0 && y < Size {
		c.g[y][x] = p
	}
}

// sym sets a pixel and its mirror.
func (c canvas) sym(x, y int, p uint8) {
	c.set(x, y, p)
	c.set(Size-1-x, y, p)
}

// row fills y from x0 to x1, both included.
func (c canvas) row(y, x0, x1 int, p uint8) {
	for x := x0; x <= x1; x++ {
		c.set(x, y, p)
	}
}

// symCol fills x from y0 to y1, both included, and its mirror.
func (c canvas) symCol(x, y0, y1 int, p uint8) {
	for y := y0; y <= y1; y++ {
		c.sym(x, y, p)
	}
}

// outline draws the dark line a sprite stands out by: every empty pixel that
// touches a drawn one.
func (c canvas) outline() {
	var edge [][2]int
	for y := range Size {
		for x := range Size {
			if c.g[y][x] != pNone {
				continue
			}
			for _, d := range [][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
				nx, ny := x+d[0], y+d[1]
				if nx >= 0 && nx < Size && ny >= 0 && ny < Size && c.g[ny][nx] != pNone {
					edge = append(edge, [2]int{x, y})
					break
				}
			}
		}
	}
	for _, e := range edge {
		c.g[e[1]][e[0]] = pLine
	}
}

// --- Eyes -------------------------------------------------------------------

const (
	eyesDots = iota
	eyesWide
	eyesTall
	eyesShut
	eyesBrows
	eyesGlasses
	eyesShades
	eyesPatch
	eyesVisor
)

// eyeOdds is how often each pair of eyes comes up: the plain ones most, what
// covers an eye least.
var eyeOdds = []int{eyesDots, eyesDots, eyesWide, eyesWide, eyesWide, eyesTall, eyesTall, eyesShut,
	eyesBrows, eyesBrows, eyesGlasses, eyesShades, eyesPatch}

// eyes are drawn on row 6; a brow, where there is one, on row 5.
var eyes = []func(canvas){
	eyesDots: func(c canvas) { c.sym(4, 6, pEye) },
	eyesWide: func(c canvas) {
		c.sym(3, 6, pWhite)
		c.sym(4, 6, pEye)
	},
	eyesTall: func(c canvas) {
		c.sym(4, 5, pEye)
		c.sym(4, 6, pEye)
	},
	eyesShut: func(c canvas) {
		c.sym(3, 6, pLine)
		c.sym(4, 6, pLine)
	},
	eyesBrows: func(c canvas) {
		c.sym(3, 6, pWhite)
		c.sym(4, 6, pEye)
		c.sym(3, 5, pHair)
		c.sym(4, 5, pHair)
	},
	eyesGlasses: func(c canvas) {
		c.sym(3, 6, pWhite)
		c.sym(4, 6, pEye)
		c.sym(2, 6, pTrimD)
		c.sym(5, 6, pTrimD)
	},
	eyesShades: func(c canvas) { c.row(6, 2, 9, pLine) },
	eyesPatch: func(c canvas) {
		c.set(3, 6, pWhite)
		c.set(4, 6, pEye)
		c.row(5, 6, 9, pLine)
		c.row(6, 7, 8, pLine)
	},
	eyesVisor: func(c canvas) {
		c.row(6, 3, 8, pEye)
		c.row(5, 3, 8, pLine)
		c.set(4, 6, pWhite)
	},
}

// --- Mouths -----------------------------------------------------------------

const (
	mouthFlat = iota
	mouthSmile
	mouthGrin
	mouthOpen
	mouthFrown
	mouthMustache
	mouthBeard
	mouthTusks
	mouthGrille
)

// mouths are drawn on row 8.
var mouths = []func(canvas){
	mouthFlat: func(c canvas) { c.sym(5, 8, pMouth) },
	mouthSmile: func(c canvas) {
		c.sym(4, 8, pMouth)
		c.sym(5, 9, pMouth)
	},
	mouthGrin: func(c canvas) {
		c.sym(4, 8, pMouth)
		c.sym(5, 8, pWhite)
	},
	mouthOpen: func(c canvas) {
		c.sym(5, 8, pLine)
		c.sym(5, 9, pMouth)
	},
	mouthFrown: func(c canvas) {
		c.sym(5, 8, pMouth)
		c.sym(4, 9, pMouth)
	},
	mouthMustache: func(c canvas) {
		c.row(8, 4, 7, pHair)
		c.sym(3, 8, pHair)
		c.sym(5, 9, pMouth)
	},
	mouthBeard: func(c canvas) {
		c.symCol(2, 7, 8, pHair)
		c.row(8, 3, 8, pHair)
		c.row(9, 3, 8, pHair)
		c.row(10, 4, 7, pHair)
		c.sym(5, 8, pMouth)
		c.sym(4, 9, pHairL)
	},
	mouthTusks: func(c canvas) {
		c.sym(5, 8, pMouth)
		c.sym(4, 8, pWhite)
		c.sym(4, 7, pWhite)
	},
	mouthGrille: func(c canvas) {
		c.row(8, 4, 7, pWhite)
		c.set(5, 8, pLine)
		c.set(7, 8, pLine)
	},
}

// --- Hair, and what is worn on the head -------------------------------------

const (
	hairShort = iota
	hairBowl
	hairSpiky
	hairLong
	hairMohawk
	hairBuns
	hairBig
	hairParted
	hairTail
	hairBald
	hairSides
	hairCap
	hairPointed
	hairHelmet
	hairBand
	hairHood
	hairCrown
	hairAntenna
)

// short is the cut the others start from.
func short(c canvas) {
	c.row(1, 4, 7, pHair)
	c.row(2, 3, 8, pHair)
	c.row(3, 2, 9, pHair)
	c.sym(2, 4, pHair)
	c.sym(3, 4, pHair)
	c.row(2, 4, 5, pHairL)
}

var hairs = []func(canvas){
	hairShort: short,
	hairBowl: func(c canvas) {
		c.row(1, 3, 8, pHair)
		c.row(2, 2, 9, pHair)
		c.row(3, 2, 9, pHair)
		c.row(4, 2, 9, pHair)
		c.sym(2, 5, pHair)
		c.row(2, 4, 6, pHairL)
	},
	hairSpiky: func(c canvas) {
		c.sym(3, 1, pHair)
		c.sym(5, 1, pHair)
		c.row(2, 2, 9, pHair)
		c.row(3, 2, 9, pHair)
		c.sym(2, 4, pHair)
		c.sym(3, 4, pHair)
		c.set(5, 4, pHair)
		c.row(2, 4, 5, pHairL)
	},
	hairLong: func(c canvas) {
		short(c)
		c.symCol(1, 3, 10, pHair)
		c.symCol(2, 4, 9, pHair)
	},
	hairMohawk: func(c canvas) {
		c.row(1, 5, 6, pHair)
		c.row(2, 5, 6, pHair)
		c.row(3, 5, 6, pHair)
		c.set(5, 1, pHairL)
	},
	hairBuns: func(c canvas) {
		short(c)
		c.sym(1, 1, pHair)
		c.sym(2, 1, pHair)
		c.sym(1, 2, pHair)
		c.sym(2, 2, pHair)
		c.set(1, 1, pHairL)
	},
	hairBig: func(c canvas) {
		c.row(1, 3, 8, pHair)
		c.row(2, 1, 10, pHair)
		c.row(3, 1, 10, pHair)
		c.symCol(1, 4, 6, pHair)
		c.sym(2, 4, pHair)
		c.sym(3, 4, pHair)
		c.sym(2, 5, pHair)
		c.row(2, 3, 5, pHairL)
	},
	hairParted: func(c canvas) {
		c.row(1, 4, 8, pHair)
		c.row(2, 3, 9, pHair)
		c.row(3, 2, 9, pHair)
		c.row(4, 2, 6, pHair)
		c.set(9, 4, pHair)
		c.set(2, 5, pHair)
		c.row(2, 6, 8, pHairL)
	},
	hairTail: func(c canvas) {
		short(c)
		c.set(10, 3, pHair)
		for y := 4; y <= 8; y++ {
			c.set(10, y, pHair)
		}
		c.set(10, 3, pTrim)
	},
	hairBald: func(canvas) {},
	hairSides: func(c canvas) {
		c.symCol(2, 3, 5, pHair)
		c.sym(3, 3, pHair)
		c.sym(1, 5, pHair)
	},
	hairCap: func(c canvas) {
		c.row(1, 4, 7, pTrim)
		c.row(2, 3, 8, pTrim)
		c.row(3, 2, 9, pTrim)
		c.row(4, 1, 10, pTrimD)
		c.sym(2, 5, pHair)
		c.row(2, 4, 5, pWhite)
	},
	hairPointed: func(c canvas) {
		c.row(1, 5, 6, pTrim)
		c.row(2, 4, 7, pTrim)
		c.row(3, 3, 8, pTrim)
		c.row(4, 1, 10, pTrimD)
		c.set(6, 2, pWhite)
		c.sym(2, 5, pHair)
	},
	hairHelmet: func(c canvas) {
		c.row(1, 4, 7, pMetal)
		c.row(2, 3, 8, pMetal)
		c.row(3, 2, 9, pMetal)
		c.row(4, 2, 9, pMetal)
		c.symCol(2, 5, 8, pMetal)
		c.row(4, 3, 8, pMetalD)
		c.row(5, 5, 6, pMetalD)
		c.row(1, 5, 6, pTrim)
		c.set(4, 2, pWhite)
	},
	hairBand: func(c canvas) {
		short(c)
		c.row(4, 2, 9, pTrim)
		c.set(10, 4, pTrim)
		c.set(10, 5, pTrimD)
	},
	hairHood: func(c canvas) {
		c.row(1, 3, 8, pTrim)
		c.row(2, 2, 9, pTrim)
		c.row(3, 1, 10, pTrim)
		c.symCol(1, 4, 10, pTrim)
		c.symCol(2, 4, 9, pTrim)
		c.row(3, 3, 8, pTrimD)
		c.row(4, 4, 7, pHair)
		c.sym(3, 4, pTrimD)
	},
	hairCrown: func(c canvas) {
		short(c)
		c.sym(3, 1, pTrim)
		c.sym(5, 1, pTrim)
		c.row(2, 3, 8, pTrim)
		c.set(5, 2, pWhite)
		c.set(6, 2, pTrimD)
	},
	hairAntenna: func(c canvas) {
		c.set(6, 0, pTrim)
		c.set(6, 1, pMetalD)
		c.row(2, 4, 7, pMetalD)
	},
}

// --- Colors ------------------------------------------------------------------

// Each pair is a color and its shade (a shirt's fold, a jaw) or, for hair, a
// color and its shine. A skin is its tone, its shade and the color of its
// mouth: dark red on a light skin, a lighter one where that would not read.
const (
	line  = "#1d1830"
	blush = "#f08a9c"
)

var (
	gold  = [2]string{"#f2c230", "#b9861a"}
	steel = [2]string{"#b9c4d4", "#7d8aa0"}

	skins = [][][3]string{
		KindHuman: {{"#fbd9b9", "#e0a987", "#b04a50"}, {"#f0bd8f", "#cc9263", "#a8424a"}, {"#d99b68", "#b3743f", "#8f3440"},
			{"#b9794b", "#935732", "#742a33"}, {"#8f5733", "#6d3d20", "#e39a94"}, {"#6a3f26", "#4c2a17", "#e39a94"}},
		KindElf:   {{"#fde3c8", "#e2b595", "#b04a50"}, {"#f3caa0", "#d19e70", "#a8424a"}, {"#c98f62", "#a2683f", "#8f3440"}},
		KindOrc:   {{"#86b85c", "#5f8f3e", "#34521f"}, {"#5fa37a", "#3f7d58", "#234a33"}},
		KindRobot: {{"#b9c4d4", "#7d8aa0", line}, {"#d8c48a", "#a8915a", line}, {"#9fb7a6", "#6f8a78", line}},
		KindGhost: {{"#d9ecfb", "#a9c6e0", "#7f9cc0"}, {"#e9defa", "#bdaede", "#9484c0"}},
	}

	tints = [][2]string{
		{"#2e2740", "#51486b"}, // black
		{"#5b3a26", "#83583a"}, // dark brown
		{"#94602f", "#bd864a"}, // brown
		{"#f0c84e", "#fbe590"}, // blond
		{"#d9662a", "#f29455"}, // ginger
		{"#e6e6f0", "#ffffff"}, // white
		{"#3f78dd", "#7aa8f5"}, // blue
		{"#e868aa", "#f8a2cd"}, // pink
		{"#3fae6a", "#7fd69c"}, // green
		{"#8a58d6", "#b48cf0"}, // violet
	}

	shirts = [][2]string{
		{"#cf4038", "#9c2a26"}, {"#3d6fca", "#2a4f98"}, {"#3a9c56", "#28743d"}, {"#e0ac36", "#b08021"},
		{"#7c50bd", "#5a378f"}, {"#2c9d9d", "#1d7474"}, {"#e2e2ec", "#b0b0c2"}, {"#7d5a3a", "#5a3f27"},
	}

	trims = [][2]string{
		{"#d8403a", "#a02a27"}, {"#3f74d0", "#2b529c"}, {"#3da25a", "#2a7740"}, {"#ecb93a", "#b88a22"},
		{"#8556c8", "#603c98"}, {"#e8e8f2", "#b4b4c8"},
	}
)

// SVG is the face as an image: one path a color, a rectangle a run of pixels,
// nothing behind it (the page colors the tile). The same bytes for the same
// number, always.
func SVG(id uint32) []byte {
	g, pal := Draw(id)
	var paths [pSlots]strings.Builder
	for y := range Size {
		for x := 0; x < Size; {
			p := g[y][x]
			end := x + 1
			for end < Size && g[y][end] == p {
				end++
			}
			if p != pNone {
				fmt.Fprintf(&paths[p], "M%d %dh%dv1h-%dz", x, y, end-x, end-x)
			}
			x = end
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges">`, Size, Size)
	// Two slots may share a color (the line and the eye): one path each.
	done := map[string]bool{}
	for p := pLine; p < pSlots; p++ {
		if paths[p].Len() == 0 || done[pal[p]] {
			continue
		}
		done[pal[p]] = true
		d := paths[p].String()
		for q := p + 1; q < pSlots; q++ {
			if pal[q] == pal[p] {
				d += paths[q].String()
			}
		}
		fmt.Fprintf(&b, `<path fill="%s" d="%s"/>`, pal[p], d)
	}
	b.WriteString("</svg>")
	return []byte(b.String())
}

// Hex is a face's number as a page names it: eight hex digits.
func Hex(id uint32) string { return fmt.Sprintf("%08x", id) }

// ParseHex reads Hex's form back; ok is false for anything else, 0 included.
func ParseHex(s string) (id uint32, ok bool) {
	if len(s) != 8 {
		return 0, false
	}
	var v uint32
	for _, r := range s {
		var d uint32
		switch {
		case r >= '0' && r <= '9':
			d = uint32(r - '0')
		case r >= 'a' && r <= 'f':
			d = uint32(r-'a') + 10
		default:
			return 0, false
		}
		v = v<<4 | d
	}
	return v, v != 0
}
