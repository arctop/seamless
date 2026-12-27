package qr

import "slices"

// The symbol: where the patterns and the codewords stand, and which mask it
// wears. Columns are x and rows y, both from the top left corner.

// draw places codewords in a symbol of version v and masks it.
func draw(v int, codewords []byte) *Code {
	s := newSymbol(v)
	s.place(codewords)
	best, lowest := 0, 0
	for mask := range 8 {
		s.wear(mask)
		if p := s.penalty(); mask == 0 || p < lowest {
			best, lowest = mask, p
		}
		s.wear(mask) // a mask worn twice is off again
	}
	s.wear(best)
	return &s.Code
}

// symbol is a Code being drawn. fixed marks the modules that are not the
// codewords': the function patterns, the format and the version information.
type symbol struct {
	Code
	fixed []bool
}

func newSymbol(v int) *symbol {
	size := 17 + 4*v
	s := &symbol{Code: Code{size: size, dark: make([]bool, size*size)}, fixed: make([]bool, size*size)}

	// The timing patterns, which the finder patterns then cover the ends of.
	for i := range size {
		s.fix(i, 6, i%2 == 0)
		s.fix(6, i, i%2 == 0)
	}
	// The three finder patterns, each with its light separator.
	for _, c := range [][2]int{{3, 3}, {size - 4, 3}, {3, size - 4}} {
		s.rings(c[0], c[1], 4)
	}
	// The alignment patterns, at every crossing but the finder patterns' three.
	at := versions[v].align
	for i, y := range at {
		for j, x := range at {
			last := len(at) - 1
			if i == 0 && j == 0 || i == 0 && j == last || i == last && j == 0 {
				continue
			}
			s.rings(x, y, 2)
		}
	}
	s.format(0) // its place is taken; each mask writes its own
	if v >= 7 {
		info := versionInfo(v)
		for i := range 18 {
			dark := info>>i&1 != 0
			s.fix(size-11+i%3, i/3, dark)
			s.fix(i/3, size-11+i%3, dark)
		}
	}
	return s
}

// fix sets a module no codeword stands on. One outside the symbol is left
// out: a finder pattern's separator has two sides there.
func (s *symbol) fix(x, y int, dark bool) {
	if x < 0 || y < 0 || x >= s.size || y >= s.size {
		return
	}
	s.dark[y*s.size+x], s.fixed[y*s.size+x] = dark, true
}

// rings draws a finder pattern with its separator (out is 4) or an alignment
// pattern (out is 2) around its center: squares one inside the other, dark
// but for the second and the fifth from the center.
func (s *symbol) rings(cx, cy, out int) {
	for dy := -out; dy <= out; dy++ {
		for dx := -out; dx <= out; dx++ {
			ring := max(dx, -dx, dy, -dy)
			dark := ring != 2 && ring != 4
			if out == 2 {
				dark = ring != 1
			}
			s.fix(cx+dx, cy+dy, dark)
		}
	}
}

// format writes the format information of mask, twice, and the one module
// beside it that is always dark.
func (s *symbol) format(mask int) {
	info := formatInfo(mask)
	for i := range 15 {
		dark := info>>i&1 != 0
		// Around the top left finder pattern, past the timing patterns.
		switch {
		case i < 6:
			s.fix(8, i, dark)
		case i < 8:
			s.fix(8, i+1, dark)
		case i == 8:
			s.fix(7, 8, dark)
		default:
			s.fix(14-i, 8, dark)
		}
		// Under the top right one, then beside the bottom left one.
		if i < 8 {
			s.fix(s.size-1-i, 8, dark)
		} else {
			s.fix(8, s.size-15+i, dark)
		}
	}
	s.fix(8, s.size-8, true)
}

// place writes codewords, the highest bit first, into the modules that are
// free: in pairs of columns from the right, up and down by turns, past the
// column of the timing pattern. What no codeword reaches stays light.
func (s *symbol) place(codewords []byte) {
	i := 0
	up := true
	for right := s.size - 1; right > 0; right -= 2 {
		if right == 6 {
			right--
		}
		for n := range s.size {
			y := n
			if up {
				y = s.size - 1 - n
			}
			for _, x := range [2]int{right, right - 1} {
				if s.fixed[y*s.size+x] || i == len(codewords)*8 {
					continue
				}
				s.dark[y*s.size+x] = codewords[i/8]>>(7-i%8)&1 != 0
				i++
			}
		}
		up = !up
	}
}

// wear turns over the codewords' modules mask names and writes the mask's
// format information.
func (s *symbol) wear(mask int) {
	for y := range s.size {
		for x := range s.size {
			if at := y*s.size + x; !s.fixed[at] && masked(mask, x, y) {
				s.dark[at] = !s.dark[at]
			}
		}
	}
	s.format(mask)
}

// masked is the condition of each data mask (table 10 of the standard, whose
// i is the row and j the column).
func masked(mask, x, y int) bool {
	switch mask {
	case 0:
		return (y+x)%2 == 0
	case 1:
		return y%2 == 0
	case 2:
		return x%3 == 0
	case 3:
		return (y+x)%3 == 0
	case 4:
		return (y/2+x/3)%2 == 0
	case 5:
		return y*x%2+y*x%3 == 0
	case 6:
		return (y*x%2+y*x%3)%2 == 0
	default:
		return ((y+x)%2+y*x%3)%2 == 0
	}
}

// penalty is how hard the symbol is to read, by the standard's four features
// (table 11): the mask with the lowest is worn.
func (s *symbol) penalty() int {
	total, dark := 0, 0
	column := make([]bool, s.size)
	for i := range s.size {
		for y := range column {
			column[y] = s.dark[y*s.size+i]
		}
		total += linePenalty(s.row(i)) + linePenalty(column)
	}
	for y := range s.size {
		row := s.row(y)
		for x, d := range row {
			if d {
				dark++
			}
			// A block of two by two in one color.
			if x > 0 && y > 0 && row[x-1] == d && s.row(y - 1)[x-1] == d && s.row(y - 1)[x] == d {
				total += 3
			}
		}
	}
	// Ten for each whole 5% the dark modules are away from half of all.
	all := len(s.dark)
	return total + 10*(max(2*dark-all, all-2*dark)*10/all)
}

func (s *symbol) row(y int) []bool { return s.dark[y*s.size : (y+1)*s.size] }

// What a reader takes for a finder pattern, 1:1:3:1:1, and the light modules
// beside it that make it one.
var (
	finderLike = []bool{true, false, true, true, true, false, true}
	fourLight  = make([]bool, 4)
)

// linePenalty counts two features in one row or column: runs of five and more
// in one color, and what looks like a finder pattern with four light modules
// before or after it. The modules counted are the symbol's own, not the quiet
// zone's: the standard rates the symbol.
func linePenalty(line []bool) int {
	total, run := 0, 0
	for i, d := range line {
		if i > 0 && line[i-1] == d {
			run++
		} else {
			run = 1
		}
		switch {
		case run == 5:
			total += 3
		case run > 5:
			total++
		}
		// The pattern's first module is this one.
		rest := line[i:]
		if !d || len(rest) < 7 || !slices.Equal(rest[:7], finderLike) {
			continue
		}
		if i >= 4 && slices.Equal(line[i-4:i], fourLight) || len(rest) >= 11 && slices.Equal(rest[7:11], fourLight) {
			total += 40
		}
	}
	return total
}
