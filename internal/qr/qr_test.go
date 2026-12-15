package qr

import (
	"bytes"
	"errors"
	"image/png"
	"strings"
	"testing"
)

// The worked example from the standard's literature: "HELLO WORLD" at 1-M
// encodes to these 16 data codewords, whose 10 error-correction codewords are
// known.
func TestReedSolomonKnownVector(t *testing.T) {
	data := []byte{32, 91, 11, 120, 209, 114, 220, 77, 67, 64, 236, 17, 236, 17, 236, 17}
	want := []byte{196, 35, 39, 119, 235, 215, 231, 226, 93, 23}
	got := rsRemainder(data, rsDivisor(10))
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ecc = %v, want %v", got, want)
		}
	}
}

func TestFormatBitsLevelM(t *testing.T) {
	// ISO/IEC 18004 Annex C table, level M.
	want := map[int]string{
		0: "101010000010010",
		1: "101000100100101",
		4: "100010111111001",
		7: "100101010100000",
	}
	for mask, bits := range want {
		got := formatBits(mask)
		var s strings.Builder
		for i := 14; i >= 0; i-- {
			if (got>>uint(i))&1 == 1 {
				s.WriteByte('1')
			} else {
				s.WriteByte('0')
			}
		}
		if s.String() != bits {
			t.Errorf("mask %d: %s, want %s", mask, s.String(), bits)
		}
	}
}

func TestVersionBits(t *testing.T) {
	// Version 7's information word, ISO/IEC 18004 Annex D.
	if got := versionBits(7); got != 0b000111110010010100 {
		t.Fatalf("version 7 bits = %018b", got)
	}
}

func TestAlignmentPositions(t *testing.T) {
	cases := map[int][]int{
		1:  nil,
		2:  {6, 18},
		7:  {6, 22, 38},
		15: {6, 26, 48, 70},
		32: {6, 34, 60, 86, 112, 138},
		40: {6, 30, 58, 86, 114, 142, 170},
	}
	for v, want := range cases {
		got := alignmentPositions(v)
		if len(got) != len(want) {
			t.Fatalf("v%d: %v, want %v", v, got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("v%d: %v, want %v", v, got, want)
			}
		}
	}
}

func TestDataCapacityLevelM(t *testing.T) {
	// Total data codewords at level M, from the standard's capacity table.
	want := map[int]int{1: 16, 2: 28, 5: 86, 10: 216, 20: 669, 40: 2334}
	for v, n := range want {
		if got := dataCodewords(v); got != n {
			t.Errorf("v%d: %d data codewords, want %d", v, got, n)
		}
	}
}

func TestEncodeChoosesSmallestVersion(t *testing.T) {
	cases := []struct {
		n       int
		version int
	}{
		{1, 1}, {14, 1}, {15, 2}, {26, 2}, {213, 10}, {214, 11}, {2331, 40},
	}
	for _, tc := range cases {
		c, err := Encode(strings.Repeat("a", tc.n))
		if err != nil {
			t.Fatalf("%d bytes: %v", tc.n, err)
		}
		if c.Version != tc.version || c.Size != tc.version*4+17 {
			t.Errorf("%d bytes: version %d size %d, want version %d", tc.n, c.Version, c.Size, tc.version)
		}
	}
	if _, err := Encode(strings.Repeat("a", 2332)); !errors.Is(err, ErrTooLong) {
		t.Fatalf("2332 bytes: err = %v, want ErrTooLong", err)
	}
}

func TestFinderAndTimingPatterns(t *testing.T) {
	c, err := Encode("upi://pay?pa=cafe@okbank&pn=Cafe&am=120.00&cu=INR")
	if err != nil {
		t.Fatal(err)
	}
	// top-left finder: dark ring, light ring, dark 3x3 core
	ring := func(x, y int) bool { return c.Dark(x, y) }
	for i := range 7 {
		if !ring(i, 0) || !ring(0, i) || !ring(6, i) || !ring(i, 6) {
			t.Fatalf("finder outer ring broken at %d", i)
		}
	}
	if ring(1, 1) || !ring(3, 3) || ring(7, 7) {
		t.Fatal("finder interior or separator wrong")
	}
	for i := 8; i < c.Size-8; i++ {
		if c.Dark(i, 6) != (i%2 == 0) || c.Dark(6, i) != (i%2 == 0) {
			t.Fatalf("timing pattern wrong at %d", i)
		}
	}
	if !c.Dark(8, c.Size-8) {
		t.Fatal("the dark module is light")
	}
}

// The format word is written twice; both copies must read back the same and
// name the mask the encoder chose.
func TestFormatCopiesAgree(t *testing.T) {
	c, err := Encode("https://example.test/t/ABC123")
	if err != nil {
		t.Fatal(err)
	}
	var a, b int
	for i := 0; i <= 5; i++ {
		a |= bitOf(c.Dark(8, i)) << uint(i)
	}
	a |= bitOf(c.Dark(8, 7))<<6 | bitOf(c.Dark(8, 8))<<7 | bitOf(c.Dark(7, 8))<<8
	for i := 9; i < 15; i++ {
		a |= bitOf(c.Dark(14-i, 8)) << uint(i)
	}
	for i := 0; i < 8; i++ {
		b |= bitOf(c.Dark(c.Size-1-i, 8)) << uint(i)
	}
	for i := 8; i < 15; i++ {
		b |= bitOf(c.Dark(8, c.Size-15+i)) << uint(i)
	}
	if a != b || a != formatBits(c.Mask) {
		t.Fatalf("format copies %015b / %015b, want %015b", a, b, formatBits(c.Mask))
	}
}

func TestSVG(t *testing.T) {
	c, err := Encode("hi")
	if err != nil {
		t.Fatal(err)
	}
	svg := c.SVG()
	if !strings.HasPrefix(svg, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 29 29"`) || !strings.HasSuffix(svg, "</svg>") {
		t.Fatalf("unexpected svg: %.120s", svg)
	}
}

func TestPNG(t *testing.T) {
	c, err := Encode("hi")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := c.PNG(4)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if got := img.Bounds().Dx(); got != (21+8)*4 {
		t.Fatalf("width %d, want %d", got, (21+8)*4)
	}
	// top-left finder corner is dark, quiet zone is light
	if r, _, _, _ := img.At(16, 16).RGBA(); r != 0 {
		t.Fatal("finder corner should be dark")
	}
	if r, _, _, _ := img.At(1, 1).RGBA(); r == 0 {
		t.Fatal("quiet zone should be light")
	}
	if _, err := c.PNG(0); err == nil {
		t.Fatal("scale 0 should be refused")
	}
}

func bitOf(b bool) int {
	if b {
		return 1
	}
	return 0
}
