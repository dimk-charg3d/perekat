package screen

import (
	"errors"
	"image/color"
	"testing"
)

const xmlTree = `<?xml version='1.0' encoding='UTF-8' standalone='yes' ?>
<hierarchy rotation="0">
  <node index="0" text="" class="android.widget.FrameLayout" package="com.example.bank" bounds="[0,0][1080,2400]">
    <node text="Password" class="android.widget.EditText" password="true" bounds="[100,500][980,600]" />
    <node text="Visible" class="android.widget.TextView" bounds="[10,10][500,60]" />
  </node>
</hierarchy>`

const jsonTree = `{"class":"Root","package":"com.example.chat","bounds":[0,0,1080,2400],
 "children":[{"class":"EditText","password":true,"bounds":[20,300,1000,400]},
             {"class":"TextView","text":"hello","bounds":[0,0,100,50]}]}`

func TestParseUITreeXML(t *testing.T) {
	h, err := ParseUITree([]byte(xmlTree))
	if err != nil {
		t.Fatal(err)
	}
	if h.Package != "com.example.bank" {
		t.Fatalf("package = %q", h.Package)
	}
	if len(h.Regions) != 1 || h.Regions[0] != (Region{X: 100, Y: 500, W: 880, H: 100}) {
		t.Fatalf("regions = %+v", h.Regions)
	}
}

func TestParseUITreeJSON(t *testing.T) {
	h, err := ParseUITree([]byte(jsonTree))
	if err != nil {
		t.Fatal(err)
	}
	if h.Package != "com.example.chat" {
		t.Fatalf("package = %q", h.Package)
	}
	if len(h.Regions) != 1 || h.Regions[0] != (Region{X: 20, Y: 300, W: 980, H: 100}) {
		t.Fatalf("regions = %+v", h.Regions)
	}
}

func TestParseUITreeRejectsJunk(t *testing.T) {
	if _, err := ParseUITree(nil); err == nil {
		t.Fatal("an empty tree was parsed")
	}
	if _, err := ParseUITree([]byte("text")); err == nil {
		t.Fatal("plain text was parsed")
	}
	if _, err := ParseUITree([]byte(`{"password":true`)); err == nil {
		t.Fatal("broken JSON was parsed")
	}
	if _, err := ParseUITree([]byte(`<hierarchy><node`)); err == nil {
		t.Fatal("broken XML was parsed")
	}
}

func TestHintsScaleToTheCapture(t *testing.T) {
	h := Hints{Regions: []Region{{X: 100, Y: 200, W: 50, H: 20}}, ScreenWidth: 1000, ScreenHeight: 2000}
	got := h.scaledTo(500, 1000)
	if len(got) != 1 || got[0] != (Region{X: 50, Y: 100, W: 25, H: 10}) {
		t.Fatalf("scaled = %+v", got)
	}
	if same := h.scaledTo(1000, 2000); same[0] != h.Regions[0] {
		t.Fatalf("same space = %+v", same)
	}
}

func TestHintsHashIsOrderIndependent(t *testing.T) {
	a := Hints{Package: "p", Regions: []Region{{1, 2, 3, 4}, {5, 6, 7, 8}}}
	b := Hints{Package: "p", Regions: []Region{{5, 6, 7, 8}, {1, 2, 3, 4}}}
	if a.Hash() != b.Hash() {
		t.Fatal("region order changed the hash")
	}
	c := Hints{Package: "p", Regions: []Region{{1, 2, 3, 4}}}
	if a.Hash() == c.Hash() {
		t.Fatal("different hints share a hash")
	}
}

func TestRedactorCheck(t *testing.T) {
	r := &Redactor{Denied: []string{"com.bank", "com.vault.app"}, BlockDenied: true}
	if denied, err := r.Check("com.bank"); !denied || !errors.Is(err, ErrBlockedApp) {
		t.Fatalf("com.bank = %v, %v", denied, err)
	}
	if denied, err := r.Check("com.bank.mobile"); !denied || err == nil {
		t.Fatalf("com.bank.mobile = %v, %v", denied, err)
	}
	if denied, _ := r.Check("com.bankrupt"); denied {
		t.Fatal("a prefix without a dot boundary matched")
	}
	if denied, _ := r.Check("com.other"); denied {
		t.Fatal("an unrelated package matched")
	}
	r.BlockDenied = false
	if denied, err := r.Check("com.bank"); !denied || err != nil {
		t.Fatalf("mask instead of block = %v, %v", denied, err)
	}
}

func TestMaskFillAndBlur(t *testing.T) {
	img := testImage(64, 64, func(x, y int) color.RGBA {
		return color.RGBA{R: uint8(x * 4), G: uint8(y * 4), B: 200, A: 255}
	})
	r := &Redactor{}
	masked, count := r.Mask(img, []Region{{X: 10, Y: 10, W: 20, H: 20}, {X: 100, Y: 100, W: 5, H: 5}})
	if count != 1 {
		t.Fatalf("masked %d regions, want 1", count)
	}
	if c := masked.At(15, 15).(color.RGBA); c != (color.RGBA{0, 0, 0, 255}) {
		t.Fatalf("masked pixel = %+v", c)
	}
	if masked.At(40, 40) != img.At(40, 40) {
		t.Fatal("a pixel outside the region changed")
	}
	if img.At(15, 15) == masked.At(15, 15) {
		t.Fatal("the source was modified")
	}

	r.Mode = MaskBlur
	blurred, _ := r.Mask(img, []Region{{X: 10, Y: 10, W: 20, H: 20}})
	if blurred.At(11, 11) == img.At(11, 11) {
		t.Fatal("the blur left the pixel unchanged")
	}
}

func TestDeniedPackages(t *testing.T) {
	list := DeniedPackages("com.custom.bank, ,com.other")
	found := map[string]bool{}
	for _, p := range list {
		found[p] = true
	}
	if !found["com.custom.bank"] || !found["com.other"] {
		t.Fatalf("extra packages missing: %v", list)
	}
	if !found["com.bitwarden"] {
		t.Fatal("the default denylist was dropped")
	}
}
