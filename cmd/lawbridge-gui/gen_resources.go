//go:build ignore

// gen_resources draws the LawBridge icon and writes every file made from it.
// Run it with:
//
//	go generate ./cmd/lawbridge-gui
//
// It writes, relative to this directory (where go generate runs):
//
//   - rsrc_windows_<arch>.syso: icon + manifest, which the Go linker embeds
//     into LawBridge.exe
//   - frontend/icon.png: the icon used by the UI
//   - ../../installer/LawBridge.ico and ../../installer/wizard/*.png: the
//     installer's icon and wizard images
//
// The same geometry is drawn as SVG in frontend/index.html; keep them in
// step.
package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log"
	"math"
	"os"
	"path/filepath"

	"github.com/lawless0910/LawBridge/internal/winres"
)

// Geometry in unit coordinates (0..1, y down).
const (
	inset     = 0.03
	radius    = 0.20
	deckY     = 0.66
	deckX0    = 0.16
	deckX1    = 0.84
	deckW     = 0.075
	archRX    = 0.30
	archRY    = 0.34
	archW     = 0.08
	hangerW   = 0.035
	supersamp = 5
)

var (
	bgTop    = color.NRGBA{0x17, 0x32, 0x4a, 0xff}
	bgBottom = color.NRGBA{0x0b, 0x17, 0x24, 0xff}
	teal     = color.NRGBA{0x2f, 0xd3, 0xbe, 0xff}
	deck     = color.NRGBA{0xe8, 0xee, 0xf2, 0xff}
	hangersX = []float64{0.38, 0.50, 0.62}
)

func inRoundedSquare(x, y float64) bool {
	lo, hi := inset, 1-inset
	if x < lo || x > hi || y < lo || y > hi {
		return false
	}
	cx := math.Max(lo+radius, math.Min(x, hi-radius))
	cy := math.Max(lo+radius, math.Min(y, hi-radius))
	return math.Hypot(x-cx, y-cy) <= radius
}

func distSegment(px, py, ax, ay, bx, by float64) float64 {
	dx, dy := bx-ax, by-ay
	t := ((px-ax)*dx + (py-ay)*dy) / (dx*dx + dy*dy)
	t = math.Max(0, math.Min(1, t))
	return math.Hypot(px-(ax+t*dx), py-(ay+t*dy))
}

func archY(x float64) float64 {
	u := (x - 0.5) / archRX
	return deckY - archRY*math.Sqrt(math.Max(0, 1-u*u))
}

func onArch(x, y float64) bool {
	if y > deckY {
		return false
	}
	dx, dy := x-0.5, y-deckY
	f := dx*dx/(archRX*archRX) + dy*dy/(archRY*archRY) - 1
	g := 2 * math.Hypot(dx/(archRX*archRX), dy/(archRY*archRY))
	return g > 0 && math.Abs(f/g) <= archW/2
}

// gradient is the background colour at t: 0 at the top, 1 at the bottom.
func gradient(t float64) color.NRGBA {
	return color.NRGBA{
		R: uint8(float64(bgTop.R) + t*(float64(bgBottom.R)-float64(bgTop.R))),
		G: uint8(float64(bgTop.G) + t*(float64(bgBottom.G)-float64(bgTop.G))),
		B: uint8(float64(bgTop.B) + t*(float64(bgBottom.B)-float64(bgTop.B))),
		A: 0xff,
	}
}

// arch paints the arch and its hangers over c.
func arch(c color.NRGBA, x, y float64) color.NRGBA {
	for _, hx := range hangersX {
		if distSegment(x, y, hx, archY(hx), hx, deckY) <= hangerW/2 {
			c = mix(c, teal, 0.85)
		}
	}
	if onArch(x, y) {
		c = teal
	}
	return c
}

// iconSample returns the icon's colour at (x, y), or alpha 0 outside it.
func iconSample(x, y float64) color.NRGBA {
	if !inRoundedSquare(x, y) {
		return color.NRGBA{}
	}
	c := arch(gradient((y-inset)/(1-2*inset)), x, y)
	if distSegment(x, y, deckX0, deckY, deckX1, deckY) <= deckW/2 {
		c = deck
	}
	return c
}

// The large wizard image: the bridge on the background gradient with a soft
// glow behind it, standing on a faint horizon line and mirrored in the
// water below. Lengths are in the icon's unit square unless noted.
const (
	wizardBridge = 0.90 // side of the unit square, in image widths
	wizardDeckY  = 0.46 // deck height, in image heights
	glowAlpha    = 0.12
	glowRadius   = 0.60
	reflectAlpha = 0.20 // just below the deck, fading to 0 at reflectDepth
	reflectDepth = 0.28
	horizonAlpha = 0.28
	horizonW     = 0.012
)

func wizardSampler(w, h int) func(px, py float64) color.NRGBA {
	s := wizardBridge * float64(w)
	ox := (float64(w) - s) / 2
	oy := wizardDeckY*float64(h) - deckY*s
	return func(px, py float64) color.NRGBA {
		c := gradient(math.Max(0, math.Min(1, py/float64(h))))
		x, y := (px-ox)/s, (py-oy)/s
		if g := 1 - math.Hypot(x-0.5, y-(deckY-archRY/2))/glowRadius; g > 0 {
			c = mix(c, teal, glowAlpha*g*g)
		}
		if y <= deckY {
			c = arch(c, x, y)
		} else if d := y - deckY; d < reflectDepth {
			c = mix(c, arch(c, x, deckY-d), reflectAlpha*(1-d/reflectDepth))
		}
		switch {
		case distSegment(x, y, deckX0, deckY, deckX1, deckY) <= deckW/2:
			c = deck
		case math.Abs(y-deckY) <= horizonW/2:
			c = mix(c, deck, horizonAlpha)
		}
		return c
	}
}

// Wizard image sizes for each display scale (Inno Setup 6.6+, modern
// wizard style). Setup picks the best match for the screen.
var wizardScales = []struct {
	percent     int
	large       image.Point
	smallSquare int
}{
	{100, image.Pt(202, 386), 58},
	{125, image.Pt(269, 515), 77},
	{150, image.Pt(336, 643), 97},
	{175, image.Pt(403, 772), 116},
	{200, image.Pt(430, 824), 124},
	{225, image.Pt(498, 953), 143},
	{250, image.Pt(534, 1022), 159},
}

func mix(a, b color.NRGBA, t float64) color.NRGBA {
	l := func(x, y uint8) uint8 { return uint8(float64(x) + t*(float64(y)-float64(x)) + 0.5) }
	return color.NRGBA{l(a.R, b.R), l(a.G, b.G), l(a.B, b.B), 0xff}
}

// render draws a w x h image with supersampled anti-aliasing; f gets pixel
// coordinates.
func render(w, h int, f func(px, py float64) color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	n := float64(supersamp * supersamp)
	for py := 0; py < h; py++ {
		for px := 0; px < w; px++ {
			var r, g, b, a float64
			for sy := 0; sy < supersamp; sy++ {
				for sx := 0; sx < supersamp; sx++ {
					c := f(float64(px)+(float64(sx)+0.5)/supersamp, float64(py)+(float64(sy)+0.5)/supersamp)
					ca := float64(c.A) / 255
					r += float64(c.R) * ca
					g += float64(c.G) * ca
					b += float64(c.B) * ca
					a += ca
				}
			}
			if a == 0 {
				continue
			}
			img.SetNRGBA(px, py, color.NRGBA{
				R: uint8(r/a + 0.5), G: uint8(g/a + 0.5), B: uint8(b/a + 0.5),
				A: uint8(a/n*255 + 0.5),
			})
		}
	}
	return img
}

func renderIcon(size int) *image.NRGBA {
	return render(size, size, func(px, py float64) color.NRGBA {
		return iconSample(px/float64(size), py/float64(size))
	})
}

const manifest = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly manifestVersion="1.0" xmlns="urn:schemas-microsoft-com:asm.v1" xmlns:asmv3="urn:schemas-microsoft-com:asm.v3">
    <assemblyIdentity type="win32" name="LawBridge" version="1.0.0.0" processorArchitecture="*"/>
    <description>LawBridge SSH terminal</description>
    <dependency>
        <dependentAssembly>
            <assemblyIdentity type="win32" name="Microsoft.Windows.Common-Controls" version="6.0.0.0" processorArchitecture="*" publicKeyToken="6595b64144ccf1df" language="*"/>
        </dependentAssembly>
    </dependency>
    <compatibility xmlns="urn:schemas-microsoft-com:compatibility.v1">
        <application>
            <supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}"/>
        </application>
    </compatibility>
    <asmv3:application>
        <asmv3:windowsSettings>
            <dpiAware xmlns="http://schemas.microsoft.com/SMI/2005/WindowsSettings">true/pm</dpiAware>
            <dpiAwareness xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">permonitorv2,permonitor</dpiAwareness>
        </asmv3:windowsSettings>
    </asmv3:application>
    <trustInfo xmlns="urn:schemas-microsoft-com:asm.v3">
        <security>
            <requestedPrivileges>
                <requestedExecutionLevel level="asInvoker" uiAccess="false"/>
            </requestedPrivileges>
        </security>
    </trustInfo>
</assembly>
`

func writeFile(name string, data []byte) {
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile(name, data, 0o644); err != nil {
		log.Fatal(err)
	}
}

func writePNG(name string, img image.Image) {
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		log.Fatal(err)
	}
	writeFile(name, b.Bytes())
}

func main() {
	// Every output path is relative to this directory.
	if _, err := os.Stat("gen_resources.go"); err != nil {
		log.Fatal("run from cmd/lawbridge-gui: go generate ./cmd/lawbridge-gui")
	}
	var icons []image.Image
	for _, s := range []int{16, 20, 24, 32, 40, 48, 64, 256} {
		icons = append(icons, renderIcon(s))
	}
	res := winres.Resources{IconGroupID: 3, Icons: icons, Manifest: []byte(manifest)}
	for name, m := range map[string]winres.Machine{
		"rsrc_windows_amd64.syso": winres.AMD64,
		"rsrc_windows_arm64.syso": winres.ARM64,
	} {
		obj, err := res.Syso(m)
		if err != nil {
			log.Fatal(err)
		}
		writeFile(name, obj)
	}
	writePNG("frontend/icon.png", renderIcon(128))

	ico, err := winres.ICO(icons)
	if err != nil {
		log.Fatal(err)
	}
	writeFile("../../installer/LawBridge.ico", ico)
	for _, sc := range wizardScales {
		large := render(sc.large.X, sc.large.Y, wizardSampler(sc.large.X, sc.large.Y))
		writePNG(fmt.Sprintf("../../installer/wizard/large-%d.png", sc.percent), large)
		writePNG(fmt.Sprintf("../../installer/wizard/small-%d.png", sc.percent), renderIcon(sc.smallSquare))
	}
}
