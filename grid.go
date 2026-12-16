package main

import (
	"image"
	"image/draw"
	"strings"
)

// fillLimit is the most blocks one fill command may change in Minecraft.
const fillLimit = 32768

// grid is a picture in blocks: w columns and h rows, row 0 at the top.
type grid struct {
	w, h  int
	cells []cell
}

func newGrid(w, h int) grid { return grid{w: w, h: h, cells: make([]cell, w*h)} }

func (g grid) at(x, y int) cell     { return g.cells[y*g.w+x] }
func (g grid) set(x, y int, c cell) { g.cells[y*g.w+x] = c }

// count is how many cells hold a block.
func (g grid) count() int {
	n := 0
	for _, c := range g.cells {
		if c != nothing {
			n++
		}
	}
	return n
}

// imageGrid turns an image into blocks. The transparent margin is cut off,
// the rest is scaled to maxH rows (or to maxW columns when that would be
// wider), and each cell takes the palette block nearest to the average
// colour of the pixels it covers. A cell that is less than half covered
// stays empty.
func imageGrid(src image.Image, maxW, maxH int) grid {
	b := src.Bounds()
	img := image.NewNRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(img, img.Bounds(), src, b.Min, draw.Src)
	box := opaqueBounds(img)
	if box.Empty() {
		return newGrid(0, 0)
	}
	sw, sh := box.Dx(), box.Dy()
	h := maxH
	w := (sw*h + sh/2) / sh
	if w > maxW {
		w = maxW
		h = (sh*w + sw/2) / sw
	}
	w, h = max(w, 1), max(h, 1)
	g := newGrid(w, h)
	for y := range h {
		y0 := box.Min.Y + y*sh/h
		y1 := max(box.Min.Y+(y+1)*sh/h, y0+1)
		for x := range w {
			x0 := box.Min.X + x*sw/w
			x1 := max(box.Min.X+(x+1)*sw/w, x0+1)
			var r, gr, bl, a, n uint64
			for py := y0; py < y1; py++ {
				for px := x0; px < x1; px++ {
					p := img.NRGBAAt(px, py)
					pa := uint64(p.A)
					r += uint64(p.R) * pa
					gr += uint64(p.G) * pa
					bl += uint64(p.B) * pa
					a += pa
					n++
				}
			}
			if a*2 < n*255 {
				continue
			}
			g.set(x, y, nearestBlock(rgb(uint8(r/a), uint8(gr/a), uint8(bl/a))))
		}
	}
	return g
}

// opaqueBounds is the smallest rectangle holding every pixel that is at least
// half opaque.
func opaqueBounds(img *image.NRGBA) image.Rectangle {
	var box image.Rectangle
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if img.NRGBAAt(x, y).A >= 128 {
				box = box.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	return box
}

// run is a stretch of one block in a row: columns x0 to x1, both included.
type run struct {
	x0, x1 int
	c      cell
}

// runs splits a row into its stretches of the same block, leaving out the
// empty ones.
func runs(row []cell) []run {
	var out []run
	for x := 0; x < len(row); {
		end := x
		for end+1 < len(row) && row[end+1] == row[x] {
			end++
		}
		if row[x] != nothing {
			out = append(out, run{x, end, row[x]})
		}
		x = end + 1
	}
	return out
}

// rect is a rectangle of one block in a grid, corners included.
type rect struct {
	x0, y0, x1, y1 int
	c              cell
}

// rects covers every block of a grid with rectangles, each cell once: a
// row's run, carried down for as long as the rows below hold the same run
// and none of it is covered yet. Fewer fills than one per run, and always
// the same ones for the same grid.
func rects(g grid) []rect {
	used := make([]bool, len(g.cells))
	var out []rect
	for y := range g.h {
		row := g.cells[y*g.w : (y+1)*g.w]
		for _, r := range runs(row) {
			// A run may be partly covered from above: take its free stretches.
			for x := r.x0; x <= r.x1; {
				if used[y*g.w+x] {
					x++
					continue
				}
				end := x
				for end+1 <= r.x1 && !used[y*g.w+end+1] {
					end++
				}
				bottom := y
				for bottom+1 < g.h && sameRun(g, used, x, end, bottom+1, r.c) {
					bottom++
				}
				for yy := y; yy <= bottom; yy++ {
					for xx := x; xx <= end; xx++ {
						used[yy*g.w+xx] = true
					}
				}
				out = append(out, rect{x, y, end, bottom, r.c})
				x = end + 1
			}
		}
	}
	return out
}

func sameRun(g grid, used []bool, x0, x1, y int, c cell) bool {
	for x := x0; x <= x1; x++ {
		if g.at(x, y) != c || used[y*g.w+x] {
			return false
		}
	}
	return true
}

// box is a cuboid of the world, corners included.
type box struct{ x0, y0, z0, x1, y1, z1 int }

func (b box) volume() int { return (b.x1 - b.x0 + 1) * (b.y1 - b.y0 + 1) * (b.z1 - b.z0 + 1) }

// splitBox cuts a box into pieces of at most limit blocks, as few as equal
// pieces allow.
func splitBox(b box, limit int) []box {
	if b.volume() <= limit {
		return []box{b}
	}
	dx, dy, dz := b.x1-b.x0+1, b.y1-b.y0+1, b.z1-b.z0+1
	pieces := func(n, size int) int { return (n + size - 1) / size }
	bx, by, bz, best := 1, 1, 1, dx*dy*dz+1
	for tx := 1; tx <= dx && tx <= limit; tx++ {
		for tz := 1; tz <= dz && tx*tz <= limit; tz++ {
			ty := min(dy, limit/(tx*tz))
			if n := pieces(dx, tx) * pieces(dy, ty) * pieces(dz, tz); n < best {
				bx, by, bz, best = tx, ty, tz, n
			}
		}
	}
	out := make([]box, 0, best)
	for y := b.y0; y <= b.y1; y += by {
		for z := b.z0; z <= b.z1; z += bz {
			for x := b.x0; x <= b.x1; x += bx {
				out = append(out, box{x, y, z, min(x+bx-1, b.x1), min(y+by-1, b.y1), min(z+bz-1, b.z1)})
			}
		}
	}
	return out
}

// The letters, five columns by seven rows.
var glyphs = map[rune][7]string{
	'A': {".###.", "#...#", "#...#", "#####", "#...#", "#...#", "#...#"},
	'B': {"####.", "#...#", "#...#", "####.", "#...#", "#...#", "####."},
	'C': {".###.", "#...#", "#....", "#....", "#....", "#...#", ".###."},
	'D': {"####.", "#...#", "#...#", "#...#", "#...#", "#...#", "####."},
	'E': {"#####", "#....", "#....", "####.", "#....", "#....", "#####"},
	'F': {"#####", "#....", "#....", "####.", "#....", "#....", "#...."},
	'G': {".###.", "#...#", "#....", "#.###", "#...#", "#...#", ".###."},
	'H': {"#...#", "#...#", "#...#", "#####", "#...#", "#...#", "#...#"},
	'I': {"#####", "..#..", "..#..", "..#..", "..#..", "..#..", "#####"},
	'J': {"..###", "...#.", "...#.", "...#.", "...#.", "#..#.", ".##.."},
	'K': {"#...#", "#..#.", "#.#..", "##...", "#.#..", "#..#.", "#...#"},
	'L': {"#....", "#....", "#....", "#....", "#....", "#....", "#####"},
	'M': {"#...#", "##.##", "#.#.#", "#.#.#", "#...#", "#...#", "#...#"},
	'N': {"#...#", "##..#", "#.#.#", "#..##", "#...#", "#...#", "#...#"},
	'O': {".###.", "#...#", "#...#", "#...#", "#...#", "#...#", ".###."},
	'P': {"####.", "#...#", "#...#", "####.", "#....", "#....", "#...."},
	'Q': {".###.", "#...#", "#...#", "#...#", "#.#.#", "#..#.", ".##.#"},
	'R': {"####.", "#...#", "#...#", "####.", "#.#..", "#..#.", "#...#"},
	'S': {".####", "#....", "#....", ".###.", "....#", "....#", "####."},
	'T': {"#####", "..#..", "..#..", "..#..", "..#..", "..#..", "..#.."},
	'U': {"#...#", "#...#", "#...#", "#...#", "#...#", "#...#", ".###."},
	'V': {"#...#", "#...#", "#...#", "#...#", "#...#", ".#.#.", "..#.."},
	'W': {"#...#", "#...#", "#...#", "#.#.#", "#.#.#", "##.##", "#...#"},
	'X': {"#...#", "#...#", ".#.#.", "..#..", ".#.#.", "#...#", "#...#"},
	'Y': {"#...#", "#...#", ".#.#.", "..#..", "..#..", "..#..", "..#.."},
	'Z': {"#####", "....#", "...#.", "..#..", ".#...", "#....", "#####"},
	'0': {".###.", "#...#", "#..##", "#.#.#", "##..#", "#...#", ".###."},
	'1': {"..#..", ".##..", "..#..", "..#..", "..#..", "..#..", ".###."},
	'2': {".###.", "#...#", "....#", "...#.", "..#..", ".#...", "#####"},
	'3': {"####.", "....#", "....#", ".###.", "....#", "....#", "####."},
	'4': {"...#.", "..##.", ".#.#.", "#..#.", "#####", "...#.", "...#."},
	'5': {"#####", "#....", "####.", "....#", "....#", "#...#", ".###."},
	'6': {".###.", "#....", "#....", "####.", "#...#", "#...#", ".###."},
	'7': {"#####", "....#", "...#.", "..#..", ".#...", ".#...", ".#..."},
	'8': {".###.", "#...#", "#...#", ".###.", "#...#", "#...#", ".###."},
	'9': {".###.", "#...#", "#...#", ".####", "....#", "....#", ".###."},
	'-': {".....", ".....", ".....", "#####", ".....", ".....", "....."},
	'.': {".....", ".....", ".....", ".....", ".....", ".....", "..#.."},
}

// textWidth is how many columns a line of n letters takes at a scale.
func textWidth(n, scale int) int { return max(0, (n*6-1)*scale) }

// textGrid writes a line in block letters: each dot of a letter is a square
// of scale by scale blocks of c. Letters it has no shape for are left blank.
func textGrid(text string, scale int, c cell) grid {
	letters := []rune(strings.ToUpper(text))
	g := newGrid(textWidth(len(letters), scale), 7*scale)
	for i, letter := range letters {
		shape, ok := glyphs[letter]
		if !ok {
			continue
		}
		for row, line := range shape {
			for col, dot := range line {
				if dot != '#' {
					continue
				}
				for dy := range scale {
					for dx := range scale {
						g.set((i*6+col)*scale+dx, row*scale+dy, c)
					}
				}
			}
		}
	}
	return g
}

// board is the monument for a name with no image: a signboard of one colour
// with the name in white block letters, on as many lines as makes the
// letters largest within maxW by maxH.
func board(name string, maxW, maxH int, ground cell) grid {
	name = strings.ToUpper(strings.TrimSpace(name))
	words := strings.Fields(name)
	joined := []rune(strings.Join(words, ""))
	options := [][]string{{name}}
	if len(words) > 1 {
		options = append(options, words)
	}
	for k := 2; k <= 3 && k <= len(joined); k++ {
		per := (len(joined) + k - 1) / k
		var lines []string
		for i := 0; i < len(joined); i += per {
			lines = append(lines, string(joined[i:min(i+per, len(joined))]))
		}
		options = append(options, lines)
	}
	const margin, gap = 2, 2 // in dots
	var lines []string
	scale := 0
	for _, o := range options {
		longest := 0
		for _, l := range o {
			longest = max(longest, len([]rune(l)))
		}
		dotsW := longest*6 - 1 + 2*margin
		dotsH := len(o)*7 + (len(o)-1)*gap + 2*margin
		if s := min(maxW/dotsW, maxH/dotsH); s > scale {
			lines, scale = o, s
		}
	}
	if scale == 0 { // too long for the board at any size: the board alone
		g := newGrid(maxW, maxH)
		for i := range g.cells {
			g.cells[i] = ground
		}
		return g
	}
	longest := 0
	for _, l := range lines {
		longest = max(longest, len([]rune(l)))
	}
	g := newGrid((longest*6-1+2*margin)*scale, (len(lines)*7+(len(lines)-1)*gap+2*margin)*scale)
	for i := range g.cells {
		g.cells[i] = ground
	}
	letters := bWhite
	if ground == bWhite {
		letters = blockID("black_concrete")
	}
	for i, l := range lines {
		t := textGrid(l, scale, letters)
		g.paste(t, (g.w-t.w)/2, (margin+i*(7+gap))*scale)
	}
	return g
}

// paste copies the blocks of another grid in, its top left corner at x, y.
func (g grid) paste(o grid, x, y int) {
	for oy := range o.h {
		for ox := range o.w {
			if c := o.at(ox, oy); c != nothing && x+ox >= 0 && x+ox < g.w && y+oy >= 0 && y+oy < g.h {
				g.set(x+ox, y+oy, c)
			}
		}
	}
}
