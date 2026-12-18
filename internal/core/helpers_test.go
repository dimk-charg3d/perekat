package core

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"testing"
)

func TestColumnAndDigits(t *testing.T) {
	for ref, want := range map[string]int{"A1": 0, "B2": 1, "Z": 25, "AA10": 26, "AB12": 27, "": -1, "12": -1} {
		if got := column(ref); got != want {
			t.Errorf("column(%q) = %d, want %d", ref, got, want)
		}
	}
	for name, want := range map[string]int{"slide12.xml": 12, "none": 0, "a1b2": 12} {
		if got := digits(name); got != want {
			t.Errorf("digits(%q) = %d, want %d", name, got, want)
		}
	}
}

func TestUnfinished(t *testing.T) {
	for name, want := range map[string]bool{
		"a.part":       true,
		"A.CRDOWNLOAD": true,
		"x.tmp":        true,
		".hidden":      true,
		"done.txt":     false,
		"archive.zip":  false,
	} {
		if got := unfinished(name); got != want {
			t.Errorf("unfinished(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestMirrorKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file.bin")
	if err := os.WriteFile(path, []byte("12345"), 0o644); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	key := mirrorKey("file.bin", info)
	if key != mirrorKey("file.bin", info) {
		t.Fatal("mirrorKey is not deterministic")
	}
	if want := "file.bin|5|"; len(key) <= len(want) || key[:len(want)] != want {
		t.Fatalf("mirrorKey = %q", key)
	}
}

func TestShrink(t *testing.T) {
	big := image.NewRGBA(image.Rect(0, 0, 20, 10))
	if got := shrink(big, 10, 1).Bounds(); got.Dx() != 10 || got.Dy() != 5 {
		t.Fatalf("shrunk bounds = %v", got)
	}
	// Orientation 6 is a quarter turn: width and height swap.
	if got := shrink(big, 10, 6).Bounds(); got.Dx() != 5 || got.Dy() != 10 {
		t.Fatalf("turned bounds = %v", got)
	}
	// A picture smaller than the target is not blown up.
	small := image.NewRGBA(image.Rect(0, 0, 4, 2))
	if got := shrink(small, 10, 1).Bounds(); got.Dx() != 4 || got.Dy() != 2 {
		t.Fatalf("small bounds = %v", got)
	}
	// The pixels are averaged, not just skipped.
	two := image.NewRGBA(image.Rect(0, 0, 2, 1))
	two.Set(0, 0, color.RGBA{0, 0, 0, 255})
	two.Set(1, 0, color.RGBA{255, 255, 255, 255})
	out := shrink(two, 1, 1)
	if r, _, _, _ := out.At(0, 0).RGBA(); r == 0 || r == 0xffff {
		t.Fatalf("averaged red = %d, want something between", r)
	}
}

func TestExifOrientation(t *testing.T) {
	if got := exifOrientation(bytes.NewReader([]byte("not a jpeg"))); got != 1 {
		t.Fatalf("plain data = %d", got)
	}
	if got := exifOrientation(bytes.NewReader([]byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x04, 0x00, 0x00})); got != 1 {
		t.Fatalf("jpeg without exif = %d", got)
	}

	// A little-endian Exif block that says the picture was turned by 6.
	tiff := []byte{'I', 'I', 0x2a, 0x00, 0x08, 0x00, 0x00, 0x00}
	tiff = binary.LittleEndian.AppendUint16(tiff, 1)
	entry := make([]byte, 12)
	binary.LittleEndian.PutUint16(entry[0:], 0x0112)
	binary.LittleEndian.PutUint16(entry[2:], 3)
	binary.LittleEndian.PutUint32(entry[4:], 1)
	binary.LittleEndian.PutUint16(entry[8:], 6)
	tiff = append(tiff, entry...)
	seg := append([]byte("Exif\x00\x00"), tiff...)
	jpeg := []byte{0xff, 0xd8, 0xff, 0xe1}
	jpeg = binary.BigEndian.AppendUint16(jpeg, uint16(2+len(seg)))
	jpeg = append(jpeg, seg...)
	if got := exifOrientation(bytes.NewReader(jpeg)); got != 6 {
		t.Fatalf("exif orientation = %d, want 6", got)
	}
}

// A crafted Exif block may name an IFD far outside itself. The parser must
// refuse it instead of trusting the offset.
func TestExifOrientationHugeIFDOffset(t *testing.T) {
	for _, offset := range []uint32{0xfffffffe, 0x7fffffff} {
		tiff := []byte{'I', 'I', 0x2a, 0x00}
		tiff = binary.LittleEndian.AppendUint32(tiff, offset)
		tiff = append(tiff, make([]byte, 8)...)
		seg := append([]byte("Exif\x00\x00"), tiff...)
		jpeg := []byte{0xff, 0xd8, 0xff, 0xe1}
		jpeg = binary.BigEndian.AppendUint16(jpeg, uint16(2+len(seg)))
		jpeg = append(jpeg, seg...)
		if got := exifOrientation(bytes.NewReader(jpeg)); got != 1 {
			t.Errorf("offset %#x: orientation = %d, want 1", offset, got)
		}
	}
}
