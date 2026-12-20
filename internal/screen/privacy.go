package screen

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"io"
	"sort"
	"strings"
)

// MaskMode is how a sensitive area is hidden: painted over, or blurred so the
// shape of the screen stays readable without its contents.
type MaskMode string

const (
	// MaskFill paints the area black. It is the default: nothing of the
	// original pixels survives.
	MaskFill MaskMode = "fill"
	// MaskBlur pixelates the area. It is easier to look at, but a small
	// secret in a large block can survive a weak blur, so it is opt-in.
	MaskBlur MaskMode = "blur"
)

// ErrBlockedApp says that an application is on the denylist and no picture of
// it may leave the device.
var ErrBlockedApp = errors.New("screen capture is blocked for this application")

// Hints is what a UI tree says about a picture: which application is in front
// and where its secret fields are. Bounds are pixels in the coordinate space
// of ScreenWidth by ScreenHeight; when that is zero the capture's own size is
// assumed.
type Hints struct {
	Package      string
	Regions      []Region
	ScreenWidth  int
	ScreenHeight int
}

// Hash identifies the hints: a frame rendered with other hints cannot answer
// "unchanged".
func (h Hints) Hash() string {
	regions := make([]string, 0, len(h.Regions))
	for _, r := range h.Regions {
		regions = append(regions, r.String())
	}
	sort.Strings(regions)
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%d,%d|%s", h.Package, h.ScreenWidth, h.ScreenHeight, strings.Join(regions, ";"))))
	return hex.EncodeToString(sum[:])
}

// scaledTo maps the hint regions from their coordinate space onto a captured
// picture. A phone reports its tree in display pixels while the daemon may
// have shrunk the picture already; without this the masked area would move.
func (h Hints) scaledTo(width, height int) []Region {
	if len(h.Regions) == 0 {
		return nil
	}
	sx, sy := 1.0, 1.0
	if h.ScreenWidth > 0 && width > 0 {
		sx = float64(width) / float64(h.ScreenWidth)
	}
	if h.ScreenHeight > 0 && height > 0 {
		sy = float64(height) / float64(h.ScreenHeight)
	}
	out := make([]Region, 0, len(h.Regions))
	for _, r := range h.Regions {
		out = append(out, Region{
			X: int(float64(r.X) * sx),
			Y: int(float64(r.Y) * sy),
			W: max(1, int(float64(r.W)*sx)),
			H: max(1, int(float64(r.H)*sy)),
		})
	}
	return out
}

// Redactor decides what may be captured and hides what may not.
type Redactor struct {
	// Denied lists application package names, or prefixes of them, whose
	// screen is never sent.
	Denied []string
	// BlockDenied refuses the capture of a denied application. When false
	// the whole picture is masked instead.
	BlockDenied bool
	// Mode is how fields are hidden; the default is MaskFill.
	Mode MaskMode
}

// Check reports whether an application is denied and, when it is and
// BlockDenied is set, returns ErrBlockedApp.
func (r *Redactor) Check(pkg string) (bool, error) {
	if pkg == "" || r == nil {
		return false, nil
	}
	for _, denied := range r.Denied {
		denied = strings.TrimSpace(denied)
		if denied == "" {
			continue
		}
		if pkg == denied || strings.HasPrefix(pkg, strings.TrimSuffix(denied, ".")+".") {
			if r.BlockDenied {
				return true, fmt.Errorf("%w (%s)", ErrBlockedApp, pkg)
			}
			return true, nil
		}
	}
	return false, nil
}

// Mask hides the regions of a picture and returns how many were actually
// inside it. The source is not modified.
func (r *Redactor) Mask(img image.Image, regions []Region) (image.Image, int) {
	mode := MaskFill
	if r != nil && r.Mode == MaskBlur {
		mode = MaskBlur
	}
	bounds := img.Bounds()
	dst := copyToRGBA(img)
	src := copyToRGBA(img)
	masked := 0
	for _, region := range regions {
		rect := region.Rect().Intersect(bounds)
		if rect.Empty() {
			continue
		}
		if mode == MaskBlur {
			blurRegion(dst, src, rect, 8)
		} else {
			draw.Draw(dst, rect, image.NewUniform(color.Black), image.Point{}, draw.Src)
		}
		masked++
	}
	return dst, masked
}

// blurRegion replaces each block of r with its average colour, read from src.
func blurRegion(dst, src *image.RGBA, r image.Rectangle, block int) {
	if block < 1 {
		block = 1
	}
	for y := r.Min.Y; y < r.Max.Y; y += block {
		for x := r.Min.X; x < r.Max.X; x += block {
			x1, y1 := min(x+block, r.Max.X), min(y+block, r.Max.Y)
			var rr, gg, bb, aa, n uint32
			for py := y; py < y1; py++ {
				for px := x; px < x1; px++ {
					c := src.RGBAAt(px, py)
					rr += uint32(c.R)
					gg += uint32(c.G)
					bb += uint32(c.B)
					aa += uint32(c.A)
					n++
				}
			}
			if n == 0 {
				continue
			}
			avg := color.RGBA{R: uint8(rr / n), G: uint8(gg / n), B: uint8(bb / n), A: uint8(aa / n)}
			draw.Draw(dst, image.Rect(x, y, x1, y1), image.NewUniform(avg), image.Point{}, draw.Src)
		}
	}
}

// ParseUITree reads the two trees the daemon sees: the XML of uiautomator and
// the compact JSON the Android accessibility service writes. It collects the
// package in front and the bounds of password fields; it never keeps the text
// of a field.
func ParseUITree(data []byte) (Hints, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return Hints{}, errors.New("the UI tree is empty")
	}
	switch trimmed[0] {
	case '<':
		return parseXMLTree(trimmed)
	case '{', '[':
		return parseJSONTree(trimmed)
	}
	return Hints{}, errors.New("the UI tree is neither XML nor JSON")
}

func parseXMLTree(data []byte) (Hints, error) {
	var h Hints
	dec := xml.NewDecoder(bytes.NewReader(data))
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return h, fmt.Errorf("read UI tree: %w", err)
		}
		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		attrs := make(map[string]string, len(start.Attr))
		for _, a := range start.Attr {
			attrs[a.Name.Local] = a.Value
		}
		if h.Package == "" {
			h.Package = attrs["package"]
		}
		secret := strings.EqualFold(attrs["password"], "true") || strings.EqualFold(attrs["secure"], "true")
		if !secret {
			continue
		}
		if r, ok := parseBounds(attrs["bounds"]); ok {
			h.Regions = append(h.Regions, r)
		}
	}
	return h, nil
}

// parseBounds reads the uiautomator form "[x1,y1][x2,y2]".
func parseBounds(text string) (Region, bool) {
	var x1, y1, x2, y2 int
	if _, err := fmt.Sscanf(strings.TrimSpace(text), "[%d,%d][%d,%d]", &x1, &y1, &x2, &y2); err != nil {
		return Region{}, false
	}
	if x2 <= x1 || y2 <= y1 {
		return Region{}, false
	}
	return Region{X: x1, Y: y1, W: x2 - x1, H: y2 - y1}, true
}

func parseJSONTree(data []byte) (Hints, error) {
	var root any
	if err := json.Unmarshal(data, &root); err != nil {
		return Hints{}, fmt.Errorf("read UI tree: %w", err)
	}
	var h Hints
	walkTree(root, &h)
	h.Regions = dedupeRegions(h.Regions)
	return h, nil
}

func walkTree(node any, h *Hints) { walkTreeDepth(node, h, 0) }

// walkTreeDepth stops at a sane depth: the trees the daemon sees are shallow,
// and a hostile one must not recurse the parser into a stack overflow.
func walkTreeDepth(node any, h *Hints, depth int) {
	if depth > 256 {
		return
	}
	switch n := node.(type) {
	case map[string]any:
		if h.Package == "" {
			if pkg, ok := n["package"].(string); ok {
				h.Package = pkg
			}
		}
		secret, _ := n["password"].(bool)
		if !secret {
			secret, _ = n["secure"].(bool)
		}
		if secret {
			if r, ok := jsonBounds(n["bounds"]); ok {
				h.Regions = append(h.Regions, r)
			}
		}
		for _, child := range n {
			walkTreeDepth(child, h, depth+1)
		}
	case []any:
		for _, child := range n {
			walkTreeDepth(child, h, depth+1)
		}
	}
}

// jsonBounds reads [left,top,right,bottom], the form the accessibility service
// writes, and also accepts [x,y,w,h] objects through Region.
func jsonBounds(v any) (Region, bool) {
	switch b := v.(type) {
	case []any:
		if len(b) != 4 {
			return Region{}, false
		}
		nums := make([]int, 4)
		for i, raw := range b {
			f, ok := raw.(float64)
			if !ok {
				return Region{}, false
			}
			nums[i] = int(f)
		}
		left, top, right, bottom := nums[0], nums[1], nums[2], nums[3]
		if right <= left || bottom <= top {
			return Region{}, false
		}
		return Region{X: left, Y: top, W: right - left, H: bottom - top}, true
	case map[string]any:
		raw, err := json.Marshal(b)
		if err != nil {
			return Region{}, false
		}
		var r Region
		if err := json.Unmarshal(raw, &r); err != nil || !r.Valid() {
			return Region{}, false
		}
		return r, true
	}
	return Region{}, false
}

func dedupeRegions(regions []Region) []Region {
	if len(regions) < 2 {
		return regions
	}
	seen := make(map[Region]bool, len(regions))
	out := regions[:0]
	for _, r := range regions {
		if seen[r] {
			continue
		}
		seen[r] = true
		out = append(out, r)
	}
	return out
}

// DefaultDeniedPackages are applications whose screen is masked unless the
// denylist is replaced: password managers, authenticators and banks, where a
// screenshot is a credential. It is a hook, not a guarantee: packages rename
// and new banks appear, so PEREKAT_SCREEN_DENYLIST extends it.
func DefaultDeniedPackages() []string {
	return []string{
		"com.bitwarden",
		"com.lastpass",
		"com.onepassword",
		"com.keepass2android",
		"com.google.android.apps.authenticator2",
		"com.microsoft.authenticator",
		"com.authy",
		"com.duo",
		"com.chase",
		"com.bankofamerica",
		"com.wellsfargo",
		"com.citi",
		"com.paypal",
		"com.venmo",
		"com.squareup.cash",
		"com.coinbase.android",
		"com.revolut",
		"ru.sberbankmobile",
		"com.idamob.tinkoff.android",
	}
}

// DeniedPackages returns the defaults plus a comma-separated list, which is how
// PEREKAT_SCREEN_DENYLIST is read without the screen package knowing the
// environment.
func DeniedPackages(extra string) []string {
	out := DefaultDeniedPackages()
	for _, pkg := range strings.Split(extra, ",") {
		if pkg = strings.TrimSpace(pkg); pkg != "" {
			out = append(out, pkg)
		}
	}
	return out
}
