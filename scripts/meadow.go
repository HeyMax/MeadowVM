package scripts

import (
	"bufio"
	"fmt"
	"io"
	"math"
	"math/rand"
)

// Wallpaper draws a deterministic landscape for the guest. Generating the
// small indexed XPM here avoids shipping a wallpaper or fetching remote art.
func Wallpaper(dst io.Writer) error {
	const w, h = 1280, 800
	var palette []int
	ramp := func(a, b, n int) int {
		start := len(palette)
		for i := 0; i < n; i++ {
			c := 0
			for _, k := range []int{16, 8, 0} {
				c |= (((a>>k)&255)*(n-1-i) + ((b>>k)&255)*i) / (n - 1) << k
			}
			palette = append(palette, c)
		}
		return start
	}
	sky := ramp(0x8acbc6, 0xf9eaca, 26)
	ridge := ramp(0x8cbcb3, 0x286767, 8)
	grass := ramp(0xa6ca76, 0x458768, 17)
	close := ramp(0x4c966e, 0x104e4c, 16)
	pine := ramp(0x245b54, 0x123e3d, 7)
	sun := ramp(0xffedb5, 0xfffbdf, 4)
	path := ramp(0xffe3a6, 0xdcae6c, 7)
	colors := "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz!#$%&()*+,-.:;<=>?@[]^_{|}~"
	pix := make([]byte, w*h)
	set := func(x, y, c int) {
		if x >= 0 && x < w && y >= 0 && y < h {
			pix[y*w+x] = colors[c]
		}
	}
	rng := rand.New(rand.NewSource(367))
	for x := 0; x < w; x++ {
		a := float64(x) / w
		far := 335 + 37*math.Sin(a*15) + 14*math.Cos(a*21) + 5*math.Sin(a*36)
		mid := 416 + 48*math.Sin(a*10.3-1.7) + 13*math.Sin(a*22)
		hill := 492 + 49*math.Cos(a*6.7+.48)
		front := 624 + 69*math.Sin(a*5-1.8)
		for y := 0; y < h; y++ {
			b := float64(y)
			c := sky + min(25, int(b/16+rng.Float64()))
			if math.Hypot(float64(x)-941, b-212) < 67 {
				c = sun + int(b-145)/34
			}
			if b > far {
				c = ridge
			}
			if b > mid {
				c = ridge + 3
			}
			if b > hill {
				c = grass + min(16, int((b-hill)/17+rng.Float64()))
			}
			if b > front {
				c = close + min(15, int((b-front)/16+rng.Float64()))
			}
			t := (b - 504) / 296
			if t > 0 {
				p := 890 + math.Sin(t*9.6+.5)*(36+76*t) - 105*t*t
				if math.Abs(float64(x)-p) < 4+59*t*t {
					c = path + int(5*t)
				}
			}
			set(x, y, c)
		}
	}
	tree := func(x, y, size, c int) {
		for j := 0; j < size; j++ {
			radius := int(float64(j)*(.14+.07*math.Sin(float64(j)/float64(size)*math.Pi*7)) + .5)
			for i := -radius; i <= radius; i++ {
				set(x+i, y-size+j, c)
			}
		}
	}
	for i := 0; i < 165; i++ {
		x := rng.Intn(w)
		a := float64(x) / w
		y := int(416 + 48*math.Sin(a*10.3-1.7) + 13*math.Sin(a*22))
		if y < 485 {
			tree(x, y, 6+rng.Intn(24), ridge+3)
		}
	}
	for i := 0; i < 78; i++ {
		x := rng.Intn(w)
		if x > 370 && x < 1075 {
			continue
		}
		y := int(624+69*math.Sin(float64(x)/w*5-1.8)) + rng.Intn(56)
		tree(x, y, 38+rng.Intn(136), pine+rng.Intn(4))
	}
	for i := 0; i < 1900; i++ {
		x := rng.Intn(w)
		y := 490 + rng.Intn(310)
		c := pix[y*w+x]
		if c >= colors[grass] && c <= colors[grass+16] && c <= 122 {
			for j := 0; j < 2; j++ {
				set(x+j, y, grass+rng.Intn(11))
			}
		}
	}
	b := bufio.NewWriter(dst)
	fmt.Fprintf(b, "/* XPM */\nstatic char *meadow[] = {\n\"%d %d %d 1\",\n", w, h, len(palette))
	for i, c := range palette {
		fmt.Fprintf(b, "\"%c c #%06x\",\n", colors[i], c)
	}
	for y := 0; y < h; y++ {
		fmt.Fprintf(b, "\"%s\"", pix[y*w:(y+1)*w])
		if y < h-1 {
			fmt.Fprintln(b, ",")
		}
	}
	fmt.Fprintln(b, "};")
	return b.Flush()
}
