//go:build ignore

// gen_resources makes every image file of the app from logo.png (the logo
// on a transparent background, square). Run it with:
//
//	go generate ./cmd/lawops-gui
//
// It writes, relative to this directory (where go generate runs):
//
//   - rsrc_windows_<arch>.syso: icon + manifest, which the Go linker embeds
//     into LawOps.exe
//   - frontend/icon.png: the logo used by the UI
//   - ../../installer/LawOps.ico and ../../installer/wizard/*.png: the
//     installer's icon and wizard images
package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"log"
	"math"
	"os"
	"path/filepath"

	"github.com/lawless0910/LawOps/internal/winres"
)

var (
	bgTop    = color.NRGBA{0x17, 0x32, 0x4a, 0xff}
	bgBottom = color.NRGBA{0x0b, 0x17, 0x24, 0xff}
	glow     = color.NRGBA{0xd9, 0xa4, 0x41, 0xff} // the wheel's gold
)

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

// The large wizard image: the logo on the background gradient, with a soft
// glow behind it. Lengths are in image widths unless noted.
const (
	wizardLogo  = 0.82 // logo side
	wizardLogoY = 0.40 // logo centre, in image heights
	glowAlpha   = 0.16
	glowRadius  = 0.62
)

func loadLogo() *image.NRGBA {
	f, err := os.Open("logo.png")
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	src, err := png.Decode(f)
	if err != nil {
		log.Fatal(err)
	}
	img := image.NewNRGBA(image.Rect(0, 0, src.Bounds().Dx(), src.Bounds().Dy()))
	draw.Draw(img, img.Bounds(), src, src.Bounds().Min, draw.Src)
	if img.Bounds().Dx() != img.Bounds().Dy() {
		log.Fatal("logo.png must be square")
	}
	return img
}

// scale resizes src to size x size by area averaging (each output pixel is
// the coverage-weighted mean of the source pixels under it), in
// premultiplied alpha so transparent pixels do not darken the edges.
func scale(src *image.NRGBA, size int) *image.NRGBA {
	n := src.Bounds().Dx()
	f := float64(n) / float64(size)
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		y0, y1 := float64(y)*f, float64(y+1)*f
		for x := 0; x < size; x++ {
			x0, x1 := float64(x)*f, float64(x+1)*f
			var r, g, b, a, wsum float64
			for sy := int(y0); sy < n && float64(sy) < y1; sy++ {
				wy := math.Min(y1, float64(sy+1)) - math.Max(y0, float64(sy))
				for sx := int(x0); sx < n && float64(sx) < x1; sx++ {
					w := wy * (math.Min(x1, float64(sx+1)) - math.Max(x0, float64(sx)))
					c := src.NRGBAAt(sx, sy)
					ca := float64(c.A) / 255 * w
					r += float64(c.R) * ca
					g += float64(c.G) * ca
					b += float64(c.B) * ca
					a += ca
					wsum += w
				}
			}
			if a == 0 {
				continue
			}
			dst.SetNRGBA(x, y, color.NRGBA{
				R: uint8(r/a + 0.5), G: uint8(g/a + 0.5), B: uint8(b/a + 0.5),
				A: uint8(a/wsum*255 + 0.5),
			})
		}
	}
	return dst
}

func mix(a, b color.NRGBA, t float64) color.NRGBA {
	l := func(x, y uint8) uint8 { return uint8(float64(x) + t*(float64(y)-float64(x)) + 0.5) }
	return color.NRGBA{l(a.R, b.R), l(a.G, b.G), l(a.B, b.B), 0xff}
}

func wizardLarge(logo *image.NRGBA, w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	side := int(wizardLogo*float64(w) + 0.5)
	ox, oy := (w-side)/2, int(wizardLogoY*float64(h))-side/2
	cx, cy := float64(ox)+float64(side)/2, float64(oy)+float64(side)/2
	for y := 0; y < h; y++ {
		row := mix(bgTop, bgBottom, float64(y)/float64(h-1))
		for x := 0; x < w; x++ {
			c := row
			if g := 1 - math.Hypot(float64(x)-cx, float64(y)-cy)/(glowRadius*float64(w)); g > 0 {
				c = mix(c, glow, glowAlpha*g*g)
			}
			img.SetNRGBA(x, y, c)
		}
	}
	draw.Draw(img, image.Rect(ox, oy, ox+side, oy+side), scale(logo, side), image.Point{}, draw.Over)
	return img
}

const manifest = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly manifestVersion="1.0" xmlns="urn:schemas-microsoft-com:asm.v1" xmlns:asmv3="urn:schemas-microsoft-com:asm.v3">
    <assemblyIdentity type="win32" name="LawOps" version="1.0.0.0" processorArchitecture="*"/>
    <description>LawOps SSH terminal</description>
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
		log.Fatal("run from cmd/lawops-gui: go generate ./cmd/lawops-gui")
	}
	logo := loadLogo()
	var icons []image.Image
	for _, s := range []int{16, 20, 24, 32, 40, 48, 64, 256} {
		icons = append(icons, scale(logo, s))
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
	writePNG("frontend/icon.png", scale(logo, 192))

	ico, err := winres.ICO(icons)
	if err != nil {
		log.Fatal(err)
	}
	writeFile("../../installer/LawOps.ico", ico)
	for _, sc := range wizardScales {
		writePNG(fmt.Sprintf("../../installer/wizard/large-%d.png", sc.percent), wizardLarge(logo, sc.large.X, sc.large.Y))
		writePNG(fmt.Sprintf("../../installer/wizard/small-%d.png", sc.percent), scale(logo, sc.smallSquare))
	}
}
