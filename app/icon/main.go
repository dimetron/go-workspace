// Command icon writes the app icon as a PNG of the given size: a sandbox with a
// terminal prompt for a face, and two robots in it. The blue one carries
// containers and the yellow one a ship's wheel, for Docker and Kubernetes. With
// a second argument it writes only the outlines, in black, for the menu bar.
package main

import (
	"image"
	"image/color"
	"image/png"
	"log"
	"math"
	"os"
	"strconv"
)

func main() {
	size, err := strconv.Atoi(os.Args[1])
	if err != nil {
		log.Fatal(err)
	}
	menuBar := len(os.Args) > 2
	const samples = 6 // per axis, for smooth edges
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := range size {
		for x := range size {
			var r, g, b, a float64
			for i := range samples * samples {
				u := (float64(x) + (float64(i%samples)+.5)/samples) / float64(size)
				v := (float64(y) + (float64(i/samples)+.5)/samples) / float64(size)
				c, ok := tile(u, v)
				if menuBar {
					const zoom = .74 // there is no tile around it
					c, ok = drawing(.5+(u-.5)*zoom, .515+(v-.5)*zoom, .036)
					ok = ok && c == ink
				}
				if ok {
					r, g, b, a = r+float64(c.R), g+float64(c.G), b+float64(c.B), a+1
				}
			}
			if a > 0 {
				img.SetNRGBA(x, y, color.NRGBA{uint8(r / a), uint8(g / a), uint8(b / a), uint8(255 * a / samples / samples)})
			}
		}
	}
	if err := png.Encode(os.Stdout, img); err != nil {
		log.Fatal(err)
	}
}

var (
	ink    = color.NRGBA{A: 255}
	teal   = color.NRGBA{88, 184, 167, 255}
	light  = color.NRGBA{152, 222, 208, 255}
	blue   = color.NRGBA{98, 178, 226, 255}
	yellow = color.NRGBA{242, 226, 112, 255}
)

// tile returns the colour at u, v in the unit square, or false outside.
func tile(u, v float64) (color.NRGBA, bool) {
	if rounded(u, v, .5, .5, .4, .4, .2) > 0 {
		return color.NRGBA{}, false
	}
	if c, ok := drawing(u, v, .016); ok {
		return c, true
	}
	return color.NRGBA{uint8(52 - 14*v), uint8(78 - 22*v), uint8(92 - 24*v), 255}, true
}

// drawing returns the colour at u, v, or false for the background. line is the
// width of the outlines.
func drawing(u, v, line float64) (color.NRGBA, bool) {
	small := line > .03 // drawn for the menu bar, where details would blur
	thin := line * .9

	// The box and its face.
	if segment(u, v, .385, .605, .445, .655) < thin || segment(u, v, .445, .655, .385, .705) < thin || segment(u, v, .51, .705, .605, .705) < thin {
		return ink, true
	}
	if d := rounded(u, v, .5, .655, .27, .135, .085); d < line {
		switch {
		case d > 0:
			return ink, true
		case !small && segment(u, v, .3, .58, .3, .635) < .013:
			return light, true
		}
		return teal, true
	}

	// The robots, behind it.
	for _, r := range []struct {
		x    float64
		body color.NRGBA
	}{{.375, blue}, {.625, yellow}} {
		if d := rounded(u, v, r.x, .45, .09, .09, .045); d < line {
			eye := math.Min(math.Hypot(u-r.x+.037, v-.435), math.Hypot(u-r.x-.037, v-.435))
			if d > 0 || eye < thin {
				return ink, true
			}
			return r.body, true
		}
	}

	// Containers on the head of one, a wheel on the head of the other.
	if small {
		if rounded(u, v, .375, .27, .05, .035, .01) < .01 || math.Abs(math.Hypot(u-.625, v-.265)-.04) < .018 {
			return ink, true
		}
		return color.NRGBA{}, false
	}
	for _, c := range [][2]float64{{.33, .315}, {.42, .315}, {.375, .245}} {
		if d := rounded(u, v, c[0], c[1], .031, .021, .008); d < line*.8 {
			if d > 0 {
				return ink, true
			}
			return blue, true
		}
	}
	x, y := u-.625, v-.275
	d := math.Hypot(x, y)
	spoke := math.Inf(1)
	for i := range 6 {
		sin, cos := math.Sincos(float64(i) * math.Pi / 3)
		spoke = min(spoke, segment(x, y, 0, 0, .064*sin, .064*cos))
	}
	switch rim := math.Abs(d - .045); {
	case rim < .009 || spoke < .006:
		return yellow, true
	case rim < .02 || spoke < .017 || segment(u, v, .625, .32, .625, .35) < .012:
		return ink, true
	}
	return color.NRGBA{}, false
}

// rounded returns the distance to a rectangle with round corners, negative
// inside.
func rounded(u, v, x, y, halfWidth, halfHeight, radius float64) float64 {
	dx, dy := math.Abs(u-x)-halfWidth+radius, math.Abs(v-y)-halfHeight+radius
	return math.Hypot(max(dx, 0), max(dy, 0)) + min(max(dx, dy), 0) - radius
}

// segment returns the distance from a point to a line segment.
func segment(x, y, ax, ay, bx, by float64) float64 {
	t := ((x-ax)*(bx-ax) + (y-ay)*(by-ay)) / ((bx-ax)*(bx-ax) + (by-ay)*(by-ay))
	t = min(max(t, 0), 1)
	return math.Hypot(x-ax-t*(bx-ax), y-ay-t*(by-ay))
}
