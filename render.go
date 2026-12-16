package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
)

var (
	night     = color.NRGBA{16, 21, 28, 255}
	lampLight = color.NRGBA{255, 214, 102, 255}
	paper     = color.NRGBA{232, 237, 242, 255}
)

func encodePNG(img image.Image) []byte {
	var out bytes.Buffer
	png.Encode(&out, img)
	return out.Bytes()
}

// canvas draws blocks as squares of scale pixels.
type canvas struct {
	img   *image.NRGBA
	scale int
}

func newCanvas(w, h, scale int) canvas {
	c := canvas{image.NewNRGBA(image.Rect(0, 0, w*scale, h*scale)), scale}
	for i := 0; i < len(c.img.Pix); i += 4 {
		c.img.Pix[i], c.img.Pix[i+1], c.img.Pix[i+2], c.img.Pix[i+3] = night.R, night.G, night.B, 255
	}
	return c
}

func (c canvas) block(x, y int, col color.NRGBA) {
	for dy := range c.scale {
		for dx := range c.scale {
			if p := image.Pt(x*c.scale+dx, y*c.scale+dy); p.In(c.img.Rect) {
				c.img.SetNRGBA(p.X, p.Y, col)
			}
		}
	}
}

// elevationPNG is a monument seen from the front, one square a block.
func elevationPNG(m *monument, scale int) []byte {
	g := m.elevation()
	const margin = 2
	c := newCanvas(g.w+2*margin, g.h+2*margin, scale)
	for y := range g.h {
		for x := range g.w {
			if b := g.at(x, y); b != nothing {
				c.block(x+margin, y+margin, blocks[b].rgb)
			}
		}
	}
	return encodePNG(c.img)
}

// mapPNG is the plaza from above, north at the top: the floor and roads,
// the lamps, each monument's plinth with the line of its picture, and its
// name beside it.
func mapPNG(p *plan, scale int) []byte {
	const margin = 12
	c := newCanvas(p.floor.w+2*margin, p.floor.h+2*margin, scale)
	x0, z0 := p.cx-plazaRadius-margin, p.cz-plazaRadius-margin
	for z := range p.floor.h {
		for x := range p.floor.w {
			if b := p.floor.at(x, z); b != nothing {
				c.block(x+margin, z+margin, blocks[b].rgb)
			}
		}
	}
	for _, l := range p.lamps {
		c.block(l[0]-x0, l[1]-z0, lampLight)
	}
	for _, m := range p.monuments {
		f := m.footprint()
		for z := f.z0; z <= f.z1; z++ {
			for x := f.x0; x <= f.x1; x++ {
				c.block(x-x0, z-z0, color.NRGBA{38, 38, 42, 255})
			}
		}
		// The picture stands along the middle of the plinth: draw each of
		// its columns in the colour of that column's topmost block.
		for u := range m.img.w {
			col := paper
			for v := range m.img.h {
				if b := m.img.at(u, v); b != nothing {
					col = blocks[b].rgb
					break
				}
			}
			for d := -(m.thick / 2); d <= m.thick/2; d++ {
				lat := m.imageLeft() + u
				c.block(m.cx+m.rx*lat+m.bx*d-x0, m.cz+m.rz*lat+m.bz*d-z0, col)
			}
		}
	}
	for _, m := range p.monuments {
		t := textGrid(m.Name, 1, bWhite)
		// Behind the monument, or in front of the goat.
		tx, tz := m.cx-t.w/2, m.cz+m.bz*(m.plinthD/2+12)-t.h/2
		switch {
		case m == p.monuments[0]:
			tz = m.cz + m.plinthD/2 + 8
		case m.bx != 0:
			tx, tz = m.cx+m.bx*(m.plinthD/2+4)-(1-m.bx)/2*t.w, m.cz-t.h/2
			tx = max(x0+1, min(tx, x0+p.floor.w+2*margin-t.w-1))
		}
		for y := range t.h {
			for x := range t.w {
				if t.at(x, y) != nothing {
					c.block(tx+x-x0, tz+y-z0, paper)
				}
			}
		}
	}
	return encodePNG(c.img)
}
