package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
)

// The town's measures, in blocks.
const (
	plazaRadius = 170 // the round floor
	ringRadius  = 120 // where the tools' monuments stand
	ringRoad    = 102 // the ring road, in front of them
	roadHalf    = 2.5 // half a road's width
	heightLimit = 315 // nothing is built above this y

	goatHeight = 190 // the goat's image
	goatThick  = 5
	goatDepth  = 15 // its plinth, front to back
	goatLetter = 3  // the size of a dot of its name

	toolHeight = 76 // a tool's image, at most
	toolWidth  = 84
	toolThick  = 3
	toolDepth  = 9

	// chunksPerForceload is a side of one forceload: 4 chunks a command. The
	// game takes 256, but a small server that must generate them all at once
	// stalls its main thread, and Paper's watchdog then stops the server (it
	// did, on a 250m CPU pod, 2026-12-15). The chunks are loaded a few at a
	// time, each lot waited for before the next.
	chunksPerForceload = 2
	// probesPerLoad is how many loaded-tests follow each forceload.
	probesPerLoad = 5
)

// art is what a monument shows: the blocks, and where they came from.
type art struct {
	grid   grid
	source string // "brand kit", the address it was fetched from, or "block letters"
	note   string // why it is block letters, when a fetch failed
}

// monument is a standing picture on a plinth with its name on both faces.
type monument struct {
	Name   string
	Source string
	Note   string

	img   grid // the picture, seen from the front
	label grid // the name, in sea lanterns

	cx, cz int // the centre of its plinth
	rx, rz int // one step to the right, for someone looking at its front
	bx, bz int // one step towards its back

	plinthW, plinthD, plinthH int
	thick                     int
	base                      int // the plinth's lowest layer

	blocks   int
	cmdCount int
}

func newMonument(name string, a art, letter, depth, thick int) *monument {
	m := &monument{Name: name, Source: a.source, Note: a.note, img: a.grid, plinthD: depth, thick: thick}
	m.label = textGrid(name, letter, bGlow)
	m.plinthH = m.label.h + 4*letter
	m.plinthW = max(m.img.w, m.label.w) + 4*letter
	return m
}

// place stands the monument at x, z on the ground, its back towards bx, bz.
func (m *monument) place(x, z, ground, bx, bz int) {
	m.cx, m.cz, m.bx, m.bz = x, z, bx, bz
	m.rx, m.rz = -bz, bx
	m.base = ground + 1
	m.blocks = m.plinthW*m.plinthD*m.plinthH + m.img.count()*m.thick
}

// top is the y of the monument's highest block.
func (m *monument) top() int { return m.base + m.plinthH + m.img.h - 1 }

// Where things start, counted in steps to the right of the centre.
func (m *monument) plinthLeft() int { return -(m.plinthW / 2) }
func (m *monument) imageLeft() int  { return m.plinthLeft() + (m.plinthW-m.img.w)/2 }
func (m *monument) labelLeft() int  { return m.plinthLeft() + (m.plinthW-m.label.w)/2 }
func (m *monument) labelBase() int  { return m.base + (m.plinthH-m.label.h)/2 }

// box is the part of the world from lat0 to lat1 steps to the right, y0 to
// y1 up and d0 to d1 steps towards the back.
func (m *monument) box(lat0, lat1, y0, y1, d0, d1 int) box {
	xa, za := m.cx+m.rx*lat0+m.bx*d0, m.cz+m.rz*lat0+m.bz*d0
	xb, zb := m.cx+m.rx*lat1+m.bx*d1, m.cz+m.rz*lat1+m.bz*d1
	return box{min(xa, xb), y0, min(za, zb), max(xa, xb), y1, max(za, zb)}
}

// footprint is the ground the plinth covers.
func (m *monument) footprint() box {
	return m.box(m.plinthLeft(), m.plinthLeft()+m.plinthW-1, m.base, m.top(), -(m.plinthD / 2), m.plinthD/2)
}

// elevation is the monument seen from the front: the plinth with its name,
// and the picture on it. The commands place exactly these grids.
func (m *monument) elevation() grid {
	g := newGrid(m.plinthW, m.plinthH+m.img.h)
	for y := m.img.h; y < g.h; y++ {
		for x := range g.w {
			g.set(x, y, bPlinth)
		}
	}
	g.paste(m.label, m.labelLeft()-m.plinthLeft(), m.img.h+(m.plinthH-m.label.h)-(m.labelBase()-m.base))
	g.paste(m.img, m.imageLeft()-m.plinthLeft(), 0)
	return g
}

// commands builds the monument: the plinth, the name on its front and back,
// the picture through its whole thickness, and a sheet of invisible light
// before and behind the picture so it shows at night.
func (m *monument) commands() []string {
	var out []string
	hd, ht := m.plinthD/2, m.thick/2
	out = append(out, fills(m.box(m.plinthLeft(), m.plinthLeft()+m.plinthW-1, m.base, m.base+m.plinthH-1, -hd, hd), bPlinth)...)
	for _, r := range rects(m.label) {
		y0, y1 := m.labelBase()+m.label.h-1-r.y1, m.labelBase()+m.label.h-1-r.y0
		out = append(out, fills(m.box(m.labelLeft()+r.x0, m.labelLeft()+r.x1, y0, y1, -hd, -hd), r.c)...)
		// The back reads from the other side, so the columns run the other way.
		out = append(out, fills(m.box(m.labelLeft()+m.label.w-1-r.x1, m.labelLeft()+m.label.w-1-r.x0, y0, y1, hd, hd), r.c)...)
	}
	floor := m.base + m.plinthH
	for _, r := range rects(m.img) {
		out = append(out, fills(m.box(m.imageLeft()+r.x0, m.imageLeft()+r.x1, floor+m.img.h-1-r.y1, floor+m.img.h-1-r.y0, -ht, ht), r.c)...)
	}
	for _, d := range []int{-ht - 1, ht + 1} {
		out = append(out, fills(m.box(m.imageLeft(), m.imageLeft()+m.img.w-1, floor, m.top(), d, d), bLight)...)
	}
	return out
}

// fills is the fill commands for a box of one block, each within the limit.
func fills(b box, c cell) []string {
	var out []string
	for _, p := range splitBox(b, fillLimit) {
		out = append(out, fmt.Sprintf("fill %d %d %d %d %d %d minecraft:%s", p.x0, p.y0, p.z0, p.x1, p.y1, p.z1, blocks[c].name))
	}
	return out
}

// step is one console command and the part of the town it belongs to.
type step struct {
	Cmd   string
	Stage string
}

// stage is a part of the town and how many commands and blocks it takes.
type stage struct {
	Name     string `json:"name"`
	Commands int    `json:"commands"`
	Blocks   int    `json:"blocks"`
}

// plan is the whole town: where everything stands and every command that
// builds it or takes it away. The same inputs always give the same plan.
type plan struct {
	cx, cz, ground int
	monuments      []*monument // the goat first
	floor          grid        // the plaza from above: column x-(cx-plazaRadius), row z-(cz-plazaRadius)
	lamps          [][2]int
	top            int // the highest y built
	clearTop       int // the air is cleared up to here

	load, probes, release []string
	build, clear          []step
	stages                []stage
	hash                  string
	problems              []string
}

// buildPlan lays the town out around cx, cz. goat is the centre's art and
// tools the ring's, in order.
func buildPlan(cx, cz, ground int, goat art, names []string, tools []art) *plan {
	p := &plan{cx: cx, cz: cz, ground: ground}

	g := newMonument("Darkshift", goat, goatLetter, goatDepth, goatThick)
	g.place(cx, cz, ground, 0, -1) // its front faces south
	p.monuments = append(p.monuments, g)
	for i, a := range tools {
		letter := 2
		if textWidth(len([]rune(names[i])), letter) > toolWidth {
			letter = 1
		}
		m := newMonument(names[i], a, letter, toolDepth, toolThick)
		angle := (float64(i) + 0.5) * 2 * math.Pi / float64(len(tools))
		cos, sin := math.Cos(angle), math.Sin(angle)
		x, z := cx+int(math.Round(ringRadius*cos)), cz+int(math.Round(ringRadius*sin))
		// Its front faces the centre, along whichever axis is nearer.
		if math.Abs(cos) >= math.Abs(sin) {
			m.place(x, z, ground, sign(cos), 0)
		} else {
			m.place(x, z, ground, 0, sign(sin))
		}
		p.monuments = append(p.monuments, m)
	}
	for _, m := range p.monuments {
		p.top = max(p.top, m.top())
	}
	p.clearTop = p.top + 3
	p.layFloor()
	p.placeLamps()
	p.check()
	p.commands()
	return p
}

func sign(v float64) int {
	if v < 0 {
		return -1
	}
	return 1
}

// layFloor draws the plaza: stone bricks, a rim, the ring road, and a road
// from the centre to each tool.
func (p *plan) layFloor() {
	size := 2*plazaRadius + 1
	p.floor = newGrid(size, size)
	for gz := range size {
		for gx := range size {
			dx, dz := float64(gx-plazaRadius), float64(gz-plazaRadius)
			d := math.Hypot(dx, dz)
			if d > plazaRadius {
				continue
			}
			c := bFloor
			if d > plazaRadius-2 || math.Abs(d-ringRoad) <= roadHalf {
				c = bRoad
			}
			for _, m := range p.monuments[1:] {
				if segmentDistance(dx, dz, float64(m.cx-p.cx), float64(m.cz-p.cz)) <= roadHalf {
					c = bRoad
				}
			}
			p.floor.set(gx, gz, c)
		}
	}
}

// segmentDistance is how far x, z is from the line from 0, 0 to ex, ez.
func segmentDistance(x, z, ex, ez float64) float64 {
	t := (x*ex + z*ez) / (ex*ex + ez*ez)
	t = math.Max(0, math.Min(1, t))
	return math.Hypot(x-t*ex, z-t*ez)
}

// placeLamps puts a lamp on both sides of every road, and leaves out the
// ones that would stand in a monument or off the plaza.
func (p *plan) placeLamps() {
	seen := map[[2]int]bool{}
	add := func(x, z float64) {
		at := [2]int{p.cx + int(math.Round(x)), p.cz + int(math.Round(z))}
		if seen[at] || math.Hypot(x, z) > plazaRadius-4 {
			return
		}
		for _, m := range p.monuments {
			f := m.footprint()
			if at[0] >= f.x0-2 && at[0] <= f.x1+2 && at[1] >= f.z0-2 && at[1] <= f.z1+2 {
				return
			}
		}
		seen[at] = true
		p.lamps = append(p.lamps, at)
	}
	const side = 5
	for _, m := range p.monuments[1:] {
		ex, ez := float64(m.cx-p.cx), float64(m.cz-p.cz)
		length := math.Hypot(ex, ez)
		ux, uz := ex/length, ez/length
		for d := 24.0; d < length-8; d += 18 {
			add(d*ux-side*uz, d*uz+side*ux)
			add(d*ux+side*uz, d*uz-side*ux)
		}
	}
	for i := range 32 {
		a := (float64(i) + 0.5) * 2 * math.Pi / 32
		add((ringRoad-side)*math.Cos(a), (ringRoad-side)*math.Sin(a))
		add((ringRoad+side)*math.Cos(a), (ringRoad+side)*math.Sin(a))
	}
}

// check finds what would make the town wrong: a monument on another, off
// the plaza or too high.
func (p *plan) check() {
	for i, m := range p.monuments {
		f := m.footprint()
		if m.top() > heightLimit {
			p.problems = append(p.problems, fmt.Sprintf("%s reaches y=%d, above the limit of %d.", m.Name, m.top(), heightLimit))
		}
		for _, corner := range [][2]int{{f.x0, f.z0}, {f.x0, f.z1}, {f.x1, f.z0}, {f.x1, f.z1}} {
			if math.Hypot(float64(corner[0]-p.cx), float64(corner[1]-p.cz)) > plazaRadius-2 {
				p.problems = append(p.problems, fmt.Sprintf("%s does not fit on the plaza.", m.Name))
				break
			}
		}
		for _, o := range p.monuments[:i] {
			if of := o.footprint(); f.x0 <= of.x1 && of.x0 <= f.x1 && f.z0 <= of.z1 && of.z0 <= f.z1 {
				p.problems = append(p.problems, fmt.Sprintf("%s and %s stand on the same ground.", o.Name, m.Name))
			}
		}
	}
}

// commands writes out every console command of the build and of the clear.
func (p *plan) commands() {
	// The chunks under the plaza, loaded for the length of the work.
	c0x, c1x := floorDiv(p.cx-plazaRadius, 16), floorDiv(p.cx+plazaRadius, 16)
	c0z, c1z := floorDiv(p.cz-plazaRadius, 16), floorDiv(p.cz+plazaRadius, 16)
	for z := c0z; z <= c1z; z += chunksPerForceload {
		for x := c0x; x <= c1x; x += chunksPerForceload {
			x0, z0 := x*16, z*16
			x1, z1 := min(x+chunksPerForceload-1, c1x)*16+15, min(z+chunksPerForceload-1, c1z)*16+15
			area := fmt.Sprintf("%d %d %d %d", x0, z0, x1, z1)
			p.load = append(p.load, "forceload add "+area)
			p.release = append(p.release, "forceload remove "+area)
			for _, at := range [][2]int{{x0, z0}, {x1, z0}, {x0, z1}, {x1, z1}, {(x0 + x1) / 2, (z0 + z1) / 2}} {
				p.probes = append(p.probes, fmt.Sprintf("execute if loaded %d %d %d", at[0], p.ground, at[1]))
			}
		}
	}

	// The plaza's footprint, as rectangles of the ground.
	disc := newGrid(p.floor.w, p.floor.h)
	for i, c := range p.floor.cells {
		if c != nothing {
			disc.cells[i] = bFloor
		}
	}
	x0, z0 := p.cx-plazaRadius, p.cz-plazaRadius
	var air, grass []string
	for _, r := range rects(disc) {
		air = append(air, fills(box{x0 + r.x0, p.ground + 1, z0 + r.y0, x0 + r.x1, p.clearTop, z0 + r.y1}, bAir)...)
		grass = append(grass, fills(box{x0 + r.x0, p.ground, z0 + r.y0, x0 + r.x1, p.ground, z0 + r.y1}, bGrass)...)
	}
	var floor []string
	for _, r := range rects(p.floor) {
		floor = append(floor, fills(box{x0 + r.x0, p.ground, z0 + r.y0, x0 + r.x1, p.ground, z0 + r.y1}, r.c)...)
	}
	var lamps []string
	for _, l := range p.lamps {
		lamps = append(lamps,
			fmt.Sprintf("fill %d %d %d %d %d %d minecraft:%s", l[0], p.ground+1, l[1], l[0], p.ground+3, l[1], blocks[bLampPost].name),
			fmt.Sprintf("setblock %d %d %d minecraft:%s", l[0], p.ground+4, l[1], blocks[bGlow].name))
	}

	add := func(to *[]step, name string, cmds []string, count int) {
		for _, c := range cmds {
			*to = append(*to, step{c, name})
		}
		if to == &p.build {
			p.stages = append(p.stages, stage{name, len(cmds), count})
		}
	}
	add(&p.build, "Clearing the air", air, 0)
	add(&p.build, "Floor and roads", floor, p.floor.count())
	for _, m := range p.monuments {
		cmds := m.commands()
		m.cmdCount = len(cmds)
		add(&p.build, m.Name, cmds, m.blocks)
	}
	add(&p.build, "Lamps", lamps, 4*len(p.lamps))
	add(&p.clear, "Clearing the air", air, 0)
	add(&p.clear, "Plain floor", grass, 0)

	h := sha256.New()
	for _, s := range p.build {
		h.Write([]byte(s.Cmd + "\n"))
	}
	p.hash = hex.EncodeToString(h.Sum(nil))[:12]
}

func floorDiv(a, b int) int {
	q := a / b
	if a%b != 0 && (a < 0) != (b < 0) {
		q--
	}
	return q
}

// blocksPlaced is how many blocks the whole build sets, the air not counted.
func (p *plan) blocksPlaced() int {
	n := 0
	for _, s := range p.stages {
		n += s.Blocks
	}
	return n
}
