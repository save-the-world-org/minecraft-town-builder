package main

import (
	"image/color"
	"math"
)

// A block the builder places. Its colour is the average of the block's
// texture, for choosing it from a pixel and for drawing the previews.
type blockDef struct {
	name    string // without the minecraft: namespace
	rgb     color.NRGBA
	palette bool // a pixel of an image may become this block
	lab     [3]float64
}

// A cell of a grid: 0 is nothing, any other value is an index into blocks.
type cell = uint8

const nothing cell = 0

// The names are valid for Minecraft Java 26.3, the version minecraft-server
// pins. The first entry stands for an empty cell and is never placed.
var blocks = []blockDef{
	{name: "air"},
	{name: "white_concrete", rgb: rgb(207, 213, 214), palette: true},
	{name: "orange_concrete", rgb: rgb(224, 97, 1), palette: true},
	{name: "magenta_concrete", rgb: rgb(169, 48, 159), palette: true},
	{name: "light_blue_concrete", rgb: rgb(36, 137, 199), palette: true},
	{name: "yellow_concrete", rgb: rgb(241, 175, 21), palette: true},
	{name: "lime_concrete", rgb: rgb(94, 169, 24), palette: true},
	{name: "pink_concrete", rgb: rgb(214, 101, 143), palette: true},
	{name: "gray_concrete", rgb: rgb(55, 58, 62), palette: true},
	{name: "light_gray_concrete", rgb: rgb(125, 125, 115), palette: true},
	{name: "cyan_concrete", rgb: rgb(21, 119, 136), palette: true},
	{name: "purple_concrete", rgb: rgb(100, 32, 156), palette: true},
	{name: "blue_concrete", rgb: rgb(45, 47, 143), palette: true},
	{name: "brown_concrete", rgb: rgb(96, 60, 32), palette: true},
	{name: "green_concrete", rgb: rgb(73, 91, 36), palette: true},
	{name: "red_concrete", rgb: rgb(142, 33, 33), palette: true},
	{name: "black_concrete", rgb: rgb(8, 10, 15), palette: true},
	// Two whites brighter than white concrete, so a white logo stays white.
	{name: "snow_block", rgb: rgb(249, 254, 254), palette: true},
	{name: "smooth_quartz", rgb: rgb(236, 230, 223), palette: true},
	// What the town itself is made of.
	{name: "stone_bricks", rgb: rgb(122, 121, 122)},
	{name: "polished_deepslate", rgb: rgb(72, 72, 73)},
	{name: "sea_lantern", rgb: rgb(172, 199, 190)},
	{name: "stone_brick_wall", rgb: rgb(122, 121, 122)},
	{name: "grass_block", rgb: rgb(112, 160, 70)},
	{name: "light[level=15]"},
}

var (
	bAir      = blockID("air")
	bWhite    = blockID("white_concrete")
	bFloor    = blockID("stone_bricks")
	bRoad     = blockID("polished_deepslate")
	bPlinth   = blockID("polished_deepslate")
	bGlow     = blockID("sea_lantern")
	bLampPost = blockID("stone_brick_wall")
	bGrass    = blockID("grass_block")
	bLight    = blockID("light[level=15]")
	concretes = concreteNames()
)

func init() {
	for i := range blocks {
		blocks[i].lab = oklab(blocks[i].rgb)
	}
}

func rgb(r, g, b uint8) color.NRGBA { return color.NRGBA{r, g, b, 255} }

// blockID is the cell for a block's name. It panics on a name the table does
// not hold, which only a mistake in this program can cause.
func blockID(name string) cell {
	for i, b := range blocks {
		if b.name == name {
			return cell(i)
		}
	}
	panic("no block named " + name)
}

// concreteID is the concrete of a dye colour such as "light_blue", and false
// when there is no such colour.
func concreteID(dye string) (cell, bool) {
	for i, b := range blocks {
		if b.name == dye+"_concrete" {
			return cell(i), true
		}
	}
	return nothing, false
}

func concreteNames() []string {
	var out []string
	for _, b := range blocks {
		if n := len(b.name) - len("_concrete"); n > 0 && b.name[n:] == "_concrete" {
			out = append(out, b.name[:n])
		}
	}
	return out
}

// nearestBlock is the palette block whose colour is closest to c, by distance
// in Oklab: equal steps there look like equal steps to the eye, which they
// do not in RGB.
func nearestBlock(c color.NRGBA) cell {
	lab := oklab(c)
	best, bestD := nothing, math.MaxFloat64
	for i, b := range blocks {
		if !b.palette {
			continue
		}
		dl, da, db := lab[0]-b.lab[0], lab[1]-b.lab[1], lab[2]-b.lab[2]
		if d := dl*dl + da*da + db*db; d < bestD {
			best, bestD = cell(i), d
		}
	}
	return best
}

// oklab converts an sRGB colour to Oklab (Björn Ottosson, 2020).
func oklab(c color.NRGBA) [3]float64 {
	lin := func(v uint8) float64 {
		f := float64(v) / 255
		if f <= 0.04045 {
			return f / 12.92
		}
		return math.Pow((f+0.055)/1.055, 2.4)
	}
	r, g, b := lin(c.R), lin(c.G), lin(c.B)
	l := math.Cbrt(0.4122214708*r + 0.5363325363*g + 0.0514459929*b)
	m := math.Cbrt(0.2119034982*r + 0.6806995451*g + 0.1073969566*b)
	s := math.Cbrt(0.0883024619*r + 0.2817188376*g + 0.6299787005*b)
	return [3]float64{
		0.2104542553*l + 0.7936177850*m - 0.0040720468*s,
		1.9779984951*l - 2.4285922050*m + 0.4505937099*s,
		0.0259040371*l + 0.7827717662*m - 0.8086757660*s,
	}
}
