package face

import (
	"image"
	"image/color"
	"image/png"
	"math/rand/v2"
	"os"
	"strconv"
	"testing"

	"github.com/stretchr/testify/require"
)

// sheetTiles are the five tiles as the console's dark theme colors them, for
// the sheet alone: a page takes its own from its tokens.
var sheetTiles = [Hues]string{"#db6506", "#0baa92", "#1086d3", "#7d42b8", "#bf3e88"}

func hexColor(t *testing.T, s string) color.RGBA {
	t.Helper()
	v, err := strconv.ParseUint(s[1:], 16, 32)
	require.NoError(t, err)
	return color.RGBA{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v), A: 0xff}
}

// The contact sheet, by hand: FACE_SHEET=/abs/sheet.png go test -run
// TestSheet ./internal/face writes a page of faces on their tiles, to look at
// the art after a change to it. FACE_SHEET_PICK=1 draws a room filled one
// newcomer at a time by Pick, as sessions get theirs; FACE_SHEET_SEED chooses
// another page, and FACE_SHEET_COLS a smaller one, drawn twice as large.
func TestSheet(t *testing.T) {
	path := os.Getenv("FACE_SHEET")
	if path == "" {
		t.Skip("FACE_SHEET names no file")
	}
	seed, _ := strconv.ParseUint(os.Getenv("FACE_SHEET_SEED"), 10, 64)
	rnd := rand.New(rand.NewPCG(seed, 7))
	const pad = 6
	cols, rows, scale := 12, 6, 6
	if n, err := strconv.Atoi(os.Getenv("FACE_SHEET_COLS")); err == nil && n > 0 {
		cols, rows, scale = n, max(1, n/2), 12
	}
	cell := Size*scale + pad
	img := image.NewRGBA(image.Rect(0, 0, cols*cell+pad, rows*cell+pad))
	for i := range img.Pix {
		img.Pix[i] = 0x14
		if i%4 == 3 {
			img.Pix[i] = 0xff
		}
	}
	var room []uint32
	for i := range cols * rows {
		id := rnd.Uint32() | 1
		if os.Getenv("FACE_SHEET_PICK") != "" {
			id = Pick(room, rnd.Uint32)
			room = append(room, id)
		}
		g, pal := Draw(id)
		tile := hexColor(t, sheetTiles[TraitsOf(id).Hue])
		ox, oy := pad+i%cols*cell, pad+i/cols*cell
		for y := range Size * scale {
			for x := range Size * scale {
				c := tile
				if p := g[y/scale][x/scale]; p != pNone {
					c = hexColor(t, pal[p])
				}
				img.SetRGBA(ox+x, oy+y, c)
			}
		}
	}
	f, err := os.Create(path)
	require.NoError(t, err)
	require.NoError(t, png.Encode(f, img))
	require.NoError(t, f.Close())
}
