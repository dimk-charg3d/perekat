package screen

import "testing"

func TestResolveProfiles(t *testing.T) {
	for _, name := range Profiles() {
		spec, err := Resolve(string(name))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if spec.Name != name {
			t.Fatalf("%s resolved to %s", name, spec.Name)
		}
		if spec.MaxBytes <= 0 || spec.MaxBytes > MaxBytes {
			t.Fatalf("%s max bytes = %d", name, spec.MaxBytes)
		}
	}
	if _, err := Resolve("huge"); err == nil {
		t.Fatal("an unknown profile resolved")
	}
	if spec, err := Resolve("TINY"); err != nil || spec.Name != ProfileTiny {
		t.Fatalf("case-insensitive resolve = %+v, %v", spec, err)
	}
}

func TestResolveSpecKeepsLegacy(t *testing.T) {
	spec, err := resolveSpec(Request{})
	if err != nil {
		t.Fatal(err)
	}
	if spec.MaxWidth != 1600 || spec.MaxHeight != 1200 || spec.Quality != 80 || spec.Format != "jpeg" {
		t.Fatalf("legacy spec = %+v", spec)
	}
	spec, _ = resolveSpec(Request{MaxWidth: 5000, MaxHeight: 5000, Quality: 100, Format: "png"})
	if spec.MaxWidth != 1920 || spec.MaxHeight != 1200 || spec.Quality != 100 || spec.Format != "png" {
		t.Fatalf("explicit legacy spec = %+v", spec)
	}
}

func TestResolveSpecProfileIsACeiling(t *testing.T) {
	spec, err := resolveSpec(Request{Profile: "tiny", MaxWidth: 1920, Quality: 95})
	if err != nil {
		t.Fatal(err)
	}
	if spec.MaxWidth != 720 || spec.Quality != 60 {
		t.Fatalf("tiny was loosened: %+v", spec)
	}
	spec, _ = resolveSpec(Request{Profile: "tiny", MaxWidth: 500, Quality: 40})
	if spec.MaxWidth != 500 || spec.Quality != 40 {
		t.Fatalf("tiny was not tightened: %+v", spec)
	}
	spec, _ = resolveSpec(Request{Profile: "raw", MaxWidth: 100, Format: "jpeg"})
	if spec.Format != "png" || spec.MaxWidth != 0 || spec.Quality != 0 {
		t.Fatalf("raw was changed: %+v", spec)
	}
	if _, err := resolveSpec(Request{Profile: "crisp", Format: "gif"}); err == nil {
		t.Fatal("an unknown format was accepted")
	}
	if _, err := resolveSpec(Request{Profile: "nope"}); err == nil {
		t.Fatal("an unknown profile was accepted")
	}
}
