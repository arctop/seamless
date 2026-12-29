package face

import (
	"encoding/xml"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The same number is the same face, always: its parts, its pixels, its image.
func TestFace_ANumberIsOneFace(t *testing.T) {
	for _, id := range []uint32{1, 2, 77, 0xdeadbeef, 0xffffffff} {
		require.Equal(t, TraitsOf(id), TraitsOf(id))
		g1, p1 := Draw(id)
		g2, p2 := Draw(id)
		require.Equal(t, g1, g2)
		require.Equal(t, p1, p2)
		require.Equal(t, SVG(id), SVG(id))
	}
	require.NotEqual(t, string(SVG(1)), string(SVG(1+Hues)), "the next number is another face")
	require.Equal(t, string(SVG(1)), string(SVG(2)), "a number's remainder is its tile alone: the image is the same")
	require.NotEqual(t, TraitsOf(1).Hue, TraitsOf(2).Hue)
}

// Every number draws a whole face: every part it names exists, something is
// drawn, an outline stands around it, and every color it uses is one.
func TestFace_EveryNumberDraws(t *testing.T) {
	rnd := rand.New(rand.NewPCG(1, 2))
	kinds := map[int]bool{}
	for range 5000 {
		id := rnd.Uint32()
		tr := TraitsOf(id)
		kinds[tr.Kind] = true
		require.Less(t, tr.Hue, Hues)
		require.Less(t, tr.Skin, len(skins[tr.Kind]))
		require.Less(t, tr.Hair, len(hairs))
		require.Less(t, tr.Eyes, len(eyes))
		require.Less(t, tr.Mouth, len(mouths))
		g, pal := Draw(id)
		drawn, lined := 0, 0
		for _, row := range g {
			for _, p := range row {
				require.Less(t, int(p), pSlots)
				if p != pNone {
					drawn++
					require.Regexp(t, `^#[0-9a-f]{6}$`, pal[p])
				}
				if p == pLine {
					lined++
				}
			}
		}
		require.Greater(t, drawn, 60, "a face fills most of its tile")
		require.Greater(t, lined, 15, "an outline stands around it")
		require.Less(t, drawn, Size*Size, "and the tile shows somewhere")
	}
	require.Len(t, kinds, 5, "every kind of townsfolk comes up")
}

// The image is a small, well-formed SVG of the face's own pixels: no script,
// no link, nothing behind it, and no pixel drawn twice.
func TestFace_TheImageIsItsPixels(t *testing.T) {
	rnd := rand.New(rand.NewPCG(3, 4))
	for range 500 {
		id := rnd.Uint32()
		svg := string(SVG(id))
		require.True(t, strings.HasPrefix(svg, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 12 12" shape-rendering="crispEdges">`), svg)
		require.Less(t, len(svg), 2600, "it stays a small image")
		for _, never := range []string{"<script", "href", "<image", "<style", "url("} {
			require.NotContains(t, svg, never)
		}
		var doc struct {
			Paths []struct {
				Fill string `xml:"fill,attr"`
				D    string `xml:"d,attr"`
			} `xml:"path"`
		}
		require.NoError(t, xml.Unmarshal([]byte(svg), &doc))
		g, pal := Draw(id)
		want := 0
		for _, row := range g {
			for _, p := range row {
				if p != pNone {
					want++
				}
			}
		}
		got, fills := 0, map[string]bool{}
		for _, p := range doc.Paths {
			require.False(t, fills[p.Fill], "one path a color")
			fills[p.Fill] = true
			for _, run := range strings.Split(strings.TrimPrefix(p.D, "M"), "M") {
				var x, y, w, back int
				_, err := fmtSscanf(run, &x, &y, &w, &back)
				require.NoError(t, err, run)
				require.Equal(t, w, back)
				for i := range w {
					require.Equal(t, p.Fill, pal[g[y][x+i]], "the run is that color's pixels")
				}
				got += w
			}
		}
		require.Equal(t, want, got, "every drawn pixel once")
	}
}

// A newcomer is unlike the room: the first five are on five tiles, twenty
// share no face and no pair of them looks alike, and a tile is never left
// empty while another holds two more.
func TestPick_ANewcomerIsUnlikeTheRoom(t *testing.T) {
	for seed := range uint64(40) {
		rnd := rand.New(rand.NewPCG(seed, 9))
		var room []uint32
		var on [Hues]int
		for i := range 20 {
			id := Pick(room, rnd.Uint32)
			require.NotZero(t, id)
			for _, other := range room {
				require.GreaterOrEqual(t, Distance(id, other), 6, "seed %d: %08x is too like %08x", seed, id, other)
			}
			room = append(room, id)
			on[TraitsOf(id).Hue]++
			least, most := on[0], on[0]
			for _, n := range on {
				least, most = min(least, n), max(most, n)
			}
			require.LessOrEqual(t, most-least, 1, "seed %d after %d: the tiles fill evenly", seed, i+1)
		}
	}
	require.Zero(t, Distance(7, 7))
}

// A name picks one face and keeps it; a face's number is written as eight hex
// digits and read back, and nothing else is a face.
func TestFace_NamesAndNumbers(t *testing.T) {
	require.Equal(t, FromString("01MAZGH3ZEJHWF1HG2PBYRYFDV"), FromString("01MAZGH3ZEJHWF1HG2PBYRYFDV"))
	require.NotEqual(t, FromString("a"), FromString("b"))
	require.NotZero(t, FromString(""))
	for _, id := range []uint32{1, 0x0000beef, 0xffffffff} {
		got, ok := ParseHex(Hex(id))
		require.True(t, ok)
		require.Equal(t, id, got)
		require.Len(t, Hex(id), 8)
	}
	for _, bad := range []string{"", "00000000", "1234567", "123456789", "DEADBEEF", "0x123456", "../../etc", "1234567g"} {
		_, ok := ParseHex(bad)
		require.False(t, ok, bad)
	}
}

// fmtSscanf reads one run of a path: "x yhwv1h-wz".
func fmtSscanf(run string, x, y, w, back *int) (int, error) {
	return fmt.Sscanf(run, "%d %dh%dv1h-%dz", x, y, w, back)
}
