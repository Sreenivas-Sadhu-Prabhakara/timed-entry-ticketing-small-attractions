// Package qr encodes text as a QR Code (ISO/IEC 18004) and draws it as SVG or
// PNG.
//
// Each reminder can carry a payment code — a UPI link with the amount filled in,
// or the shop's QR Ph code re-issued for the balance — that the customer scans
// or saves to the gallery and opens from their payment app. The tool must not
// fetch these from an online generator, so it carries its own encoder: byte
// mode, error-correction level M, versions 1 to 40, with the mask chosen by the
// standard's penalty rules.
//
// shortcut: level M only (15% recovery); add L/Q/H tables if a printed card
// ever needs a logo over it.
package qr

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"
)

// Code is a finished symbol: Size x Size modules, true = dark.
type Code struct {
	Version int
	Size    int
	Mask    int
	modules [][]bool
	isFunc  [][]bool
}

// Dark reports whether the module at column x, row y is dark.
func (c *Code) Dark(x, y int) bool { return c.modules[y][x] }

// Level M tables, indexed by version (index 0 unused).
var eccPerBlock = [41]int{-1,
	10, 16, 26, 18, 24, 16, 18, 22, 22, 26, 30, 22, 22, 24, 24, 28, 28, 26, 26, 26,
	26, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28, 28}

var numBlocks = [41]int{-1,
	1, 1, 1, 2, 2, 4, 4, 4, 5, 5, 5, 8, 9, 9, 10, 10, 11, 13, 14, 16,
	17, 17, 18, 20, 21, 23, 25, 26, 28, 29, 31, 33, 35, 37, 38, 40, 43, 45, 47, 49}

// ErrTooLong means the text does not fit in a version-40 symbol at level M.
var ErrTooLong = errors.New("text is too long for a QR code")

// Encode builds the smallest symbol that holds text.
func Encode(text string) (*Code, error) {
	data := []byte(text)
	version := 0
	for v := 1; v <= 40; v++ {
		ccBits := 8
		if v >= 10 {
			ccBits = 16
		}
		if 4+ccBits+len(data)*8 <= dataCodewords(v)*8 {
			version = v
			break
		}
	}
	if version == 0 {
		return nil, fmt.Errorf("%w (%d bytes)", ErrTooLong, len(data))
	}

	ccBits := 8
	if version >= 10 {
		ccBits = 16
	}
	var bits bitBuffer
	bits.append(0x4, 4) // byte mode
	bits.append(len(data), ccBits)
	for _, b := range data {
		bits.append(int(b), 8)
	}
	capacity := dataCodewords(version) * 8
	bits.append(0, min(4, capacity-len(bits)))
	bits.append(0, (8-len(bits)%8)%8)
	for pad := 0xEC; len(bits) < capacity; pad ^= 0xEC ^ 0x11 {
		bits.append(pad, 8)
	}
	codewords := make([]byte, len(bits)/8)
	for i, bit := range bits {
		if bit {
			codewords[i>>3] |= 1 << (7 - uint(i&7))
		}
	}

	c := newCode(version)
	c.drawFunctionPatterns()
	c.drawCodewords(addECCAndInterleave(codewords, version))

	best, bestPenalty := 0, -1
	for mask := 0; mask < 8; mask++ {
		c.applyMask(mask)
		c.drawFormatBits(mask)
		if p := c.penalty(); bestPenalty < 0 || p < bestPenalty {
			best, bestPenalty = mask, p
		}
		c.applyMask(mask) // XOR undoes it
	}
	c.Mask = best
	c.applyMask(best)
	c.drawFormatBits(best)
	return c, nil
}

// SVG draws the symbol with the four-module quiet zone the standard requires.
// Each module is one unit; the viewer scales it.
func (c *Code) SVG() string {
	const quiet = 4
	n := c.Size + 2*quiet
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges">`, n, n)
	fmt.Fprintf(&b, `<rect width="%d" height="%d" fill="#fff"/><path fill="#000" d="`, n, n)
	for y := 0; y < c.Size; y++ {
		for x := 0; x < c.Size; x++ {
			if c.modules[y][x] {
				fmt.Fprintf(&b, "M%d %dh1v1h-1z", x+quiet, y+quiet)
			}
		}
	}
	b.WriteString(`"/></svg>`)
	return b.String()
}

// PNG draws the symbol as a black-and-white PNG at scale pixels per module,
// with the four-module quiet zone. WhatsApp attaches a PNG; it does not attach
// an SVG.
func (c *Code) PNG(scale int) ([]byte, error) {
	if scale < 1 || scale > 40 {
		return nil, fmt.Errorf("scale %d is outside 1 to 40", scale)
	}
	const quiet = 4
	n := (c.Size + 2*quiet) * scale
	img := image.NewGray(image.Rect(0, 0, n, n))
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			mx, my := x/scale-quiet, y/scale-quiet
			dark := mx >= 0 && my >= 0 && mx < c.Size && my < c.Size && c.modules[my][mx]
			if dark {
				img.SetGray(x, y, color.Gray{Y: 0})
			} else {
				img.SetGray(x, y, color.Gray{Y: 255})
			}
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

type bitBuffer []bool

func (b *bitBuffer) append(val, n int) {
	for i := n - 1; i >= 0; i-- {
		*b = append(*b, (val>>uint(i))&1 == 1)
	}
}

func rawDataModules(v int) int {
	result := (16*v+128)*v + 64
	if v >= 2 {
		align := v/7 + 2
		result -= (25*align-10)*align - 55
		if v >= 7 {
			result -= 36
		}
	}
	return result
}

func dataCodewords(v int) int {
	return rawDataModules(v)/8 - eccPerBlock[v]*numBlocks[v]
}

func addECCAndInterleave(data []byte, v int) []byte {
	blocks, eccLen := numBlocks[v], eccPerBlock[v]
	raw := rawDataModules(v) / 8
	shortBlocks := blocks - raw%blocks
	shortLen := raw / blocks
	divisor := rsDivisor(eccLen)

	all := make([][]byte, blocks)
	k := 0
	for i := range blocks {
		n := shortLen - eccLen
		if i >= shortBlocks {
			n++
		}
		dat := append([]byte(nil), data[k:k+n]...)
		k += n
		ecc := rsRemainder(dat, divisor)
		if i < shortBlocks {
			dat = append(dat, 0) // placeholder so every block has the same length
		}
		all[i] = append(dat, ecc...)
	}

	out := make([]byte, 0, raw)
	for i := range all[0] {
		for j, block := range all {
			if i != shortLen-eccLen || j >= shortBlocks {
				out = append(out, block[i])
			}
		}
	}
	return out
}

func gfMul(x, y byte) byte {
	z := 0
	for i := 7; i >= 0; i-- {
		z = (z << 1) ^ ((z >> 7) * 0x11D)
		z ^= int((y>>uint(i))&1) * int(x)
	}
	return byte(z)
}

func rsDivisor(degree int) []byte {
	result := make([]byte, degree)
	result[degree-1] = 1
	root := byte(1)
	for range degree {
		for j := range degree {
			result[j] = gfMul(result[j], root)
			if j+1 < degree {
				result[j] ^= result[j+1]
			}
		}
		root = gfMul(root, 0x02)
	}
	return result
}

func rsRemainder(data, divisor []byte) []byte {
	result := make([]byte, len(divisor))
	for _, b := range data {
		factor := b ^ result[0]
		copy(result, result[1:])
		result[len(result)-1] = 0
		for i, d := range divisor {
			result[i] ^= gfMul(d, factor)
		}
	}
	return result
}

func newCode(v int) *Code {
	size := v*4 + 17
	c := &Code{Version: v, Size: size, modules: make([][]bool, size), isFunc: make([][]bool, size)}
	for i := range size {
		c.modules[i] = make([]bool, size)
		c.isFunc[i] = make([]bool, size)
	}
	return c
}

func (c *Code) set(x, y int, dark bool) {
	c.modules[y][x] = dark
	c.isFunc[y][x] = true
}

func (c *Code) drawFunctionPatterns() {
	for i := range c.Size {
		c.set(6, i, i%2 == 0)
		c.set(i, 6, i%2 == 0)
	}
	for _, p := range [][2]int{{3, 3}, {c.Size - 4, 3}, {3, c.Size - 4}} {
		for dy := -4; dy <= 4; dy++ {
			for dx := -4; dx <= 4; dx++ {
				x, y := p[0]+dx, p[1]+dy
				if x >= 0 && x < c.Size && y >= 0 && y < c.Size {
					d := max(abs(dx), abs(dy))
					c.set(x, y, d != 2 && d != 4)
				}
			}
		}
	}
	pos := alignmentPositions(c.Version)
	n := len(pos)
	for i := range n {
		for j := range n {
			if (i == 0 && j == 0) || (i == 0 && j == n-1) || (i == n-1 && j == 0) {
				continue // these overlap the finders
			}
			for dy := -2; dy <= 2; dy++ {
				for dx := -2; dx <= 2; dx++ {
					c.set(pos[i]+dx, pos[j]+dy, max(abs(dx), abs(dy)) != 1)
				}
			}
		}
	}
	c.drawFormatBits(0) // reserve the area; redrawn once the mask is chosen
	c.drawVersion()
}

func alignmentPositions(v int) []int {
	if v == 1 {
		return nil
	}
	n := v/7 + 2
	step := (v*8 + n*3 + 5) / (n*4 - 4) * 2
	out := make([]int, n)
	out[0] = 6
	for i, pos := n-1, v*4+17-7; i >= 1; i, pos = i-1, pos-step {
		out[i] = pos
	}
	return out
}

// formatBits is the 15-bit format word for level M (indicator 00) and mask.
func formatBits(mask int) int {
	data := 0<<3 | mask
	rem := data
	for range 10 {
		rem = (rem << 1) ^ ((rem >> 9) * 0x537)
	}
	return (data<<10 | rem) ^ 0x5412
}

func (c *Code) drawFormatBits(mask int) {
	bits := formatBits(mask)
	bit := func(i int) bool { return (bits>>uint(i))&1 == 1 }
	for i := 0; i <= 5; i++ {
		c.set(8, i, bit(i))
	}
	c.set(8, 7, bit(6))
	c.set(8, 8, bit(7))
	c.set(7, 8, bit(8))
	for i := 9; i < 15; i++ {
		c.set(14-i, 8, bit(i))
	}
	for i := 0; i < 8; i++ {
		c.set(c.Size-1-i, 8, bit(i))
	}
	for i := 8; i < 15; i++ {
		c.set(8, c.Size-15+i, bit(i))
	}
	c.set(8, c.Size-8, true) // the always-dark module
}

// versionBits is the 18-bit version word, used from version 7 up.
func versionBits(v int) int {
	rem := v
	for range 12 {
		rem = (rem << 1) ^ ((rem >> 11) * 0x1F25)
	}
	return v<<12 | rem
}

func (c *Code) drawVersion() {
	if c.Version < 7 {
		return
	}
	bits := versionBits(c.Version)
	for i := range 18 {
		dark := (bits>>uint(i))&1 == 1
		a, b := c.Size-11+i%3, i/3
		c.set(a, b, dark)
		c.set(b, a, dark)
	}
}

func (c *Code) drawCodewords(data []byte) {
	i := 0
	for right := c.Size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5 // skip the vertical timing column
		}
		for vert := range c.Size {
			for j := range 2 {
				x := right - j
				y := vert
				if (right+1)&2 == 0 {
					y = c.Size - 1 - vert
				}
				if !c.isFunc[y][x] && i < len(data)*8 {
					c.modules[y][x] = (data[i>>3]>>(7-uint(i&7)))&1 == 1
					i++
				}
			}
		}
	}
}

func (c *Code) applyMask(mask int) {
	for y := range c.Size {
		for x := range c.Size {
			var invert bool
			switch mask {
			case 0:
				invert = (x+y)%2 == 0
			case 1:
				invert = y%2 == 0
			case 2:
				invert = x%3 == 0
			case 3:
				invert = (x+y)%3 == 0
			case 4:
				invert = (x/3+y/2)%2 == 0
			case 5:
				invert = x*y%2+x*y%3 == 0
			case 6:
				invert = (x*y%2+x*y%3)%2 == 0
			case 7:
				invert = ((x+y)%2+x*y%3)%2 == 0
			}
			if invert && !c.isFunc[y][x] {
				c.modules[y][x] = !c.modules[y][x]
			}
		}
	}
}

// penalty scores the symbol by the four rules of ISO/IEC 18004 section 7.8.3.
func (c *Code) penalty() int {
	n := c.Size
	at := func(x, y int, rows bool) bool {
		if rows {
			return c.modules[y][x]
		}
		return c.modules[x][y]
	}
	score := 0
	finder := []bool{true, false, true, true, true, false, true}
	for _, rows := range []bool{true, false} {
		for y := range n {
			run := 1
			for x := 1; x <= n; x++ {
				if x < n && at(x, y, rows) == at(x-1, y, rows) {
					run++
					continue
				}
				if run >= 5 {
					score += 3 + run - 5
				}
				run = 1
			}
			// a finder-like 1:1:3:1:1 with four light modules on one side
			for x := 0; x+7 <= n; x++ {
				match := true
				for k, want := range finder {
					if at(x+k, y, rows) != want {
						match = false
						break
					}
				}
				if match && (c.lightRun(x-4, x, y, rows, at) || c.lightRun(x+7, x+11, y, rows, at)) {
					score += 40
				}
			}
		}
	}
	dark := 0
	for y := range n {
		for x := range n {
			if c.modules[y][x] {
				dark++
			}
			if x+1 < n && y+1 < n {
				v := c.modules[y][x]
				if c.modules[y][x+1] == v && c.modules[y+1][x] == v && c.modules[y+1][x+1] == v {
					score += 3
				}
			}
		}
	}
	total := n * n
	k := (abs(dark*20-total*10)+total-1)/total - 1
	return score + k*10
}

// lightRun reports whether [from, to) is all light, counting outside as light
// (the quiet zone).
func (c *Code) lightRun(from, to, y int, rows bool, at func(x, y int, rows bool) bool) bool {
	for x := from; x < to; x++ {
		if x >= 0 && x < c.Size && at(x, y, rows) {
			return false
		}
	}
	return true
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
