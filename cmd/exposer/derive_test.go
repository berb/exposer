package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestLadderNeverUpscales(t *testing.T) {
	widths := []int{200, 400, 800, 1600, 2400}
	cases := []struct {
		longEdge int
		want     []int
	}{
		{2400, []int{200, 400, 800, 1600, 2400}},
		{900, []int{200, 400, 800}},
		{400, []int{200, 400}},
		// Smaller than every configured width: the photograph is still
		// published, at its own size, rather than blown up or skipped.
		{150, []int{150}},
		{0, nil},
	}
	for _, c := range cases {
		if got := ladder(widths, c.longEdge); !reflect.DeepEqual(got, c.want) {
			t.Errorf("ladder(long edge %d) = %v, want %v", c.longEdge, got, c.want)
		}
	}
}

func TestParamHashChangesWithEverythingItCovers(t *testing.T) {
	base := config{
		Derivatives: derivativeConfig{
			Widths:       []int{200, 400},
			SquareWidths: []int{200},
			Formats:      []string{"jpeg", "avif"},
			JPEGQuality:  82,
			AVIFQuality:  50,
		},
	}
	tools := map[string]string{"magick": "7.1", "exiftool": "13.50"}
	original := paramHash(base, tools)

	if paramHash(base, tools) != original {
		t.Fatal("paramHash is not stable for identical inputs (F-2, F-3)")
	}

	// Every one of these changes the bytes a derivative would have, so every
	// one has to invalidate the cache.
	changed := map[string]config{}
	c := base
	c.Derivatives.Widths = []int{200, 400, 800}
	changed["widths"] = c
	c = base
	c.Derivatives.SquareWidths = []int{200, 400}
	changed["square widths"] = c
	c = base
	c.Derivatives.Formats = []string{"jpeg"}
	changed["formats"] = c
	c = base
	c.Derivatives.JPEGQuality = 81
	changed["jpeg quality"] = c
	c = base
	c.Derivatives.AVIFQuality = 51
	changed["avif quality"] = c

	for what, cfg := range changed {
		if paramHash(cfg, tools) == original {
			t.Errorf("changing the %s did not change the parameter hash", what)
		}
	}

	// The tools render the pixels, so their versions count too.
	for _, tool := range []string{"magick", "exiftool"} {
		newer := map[string]string{"magick": "7.1", "exiftool": "13.50"}
		newer[tool] += "-next"
		if paramHash(base, newer) == original {
			t.Errorf("a new %s did not change the parameter hash", tool)
		}
	}
}

func TestPublicNameCarriesShardIdAndHash(t *testing.T) {
	// B-10: the name says which photograph, which size and which bytes.
	derivs := []derivative{
		{Cache: "e7/e7a82ee2493d05a7/1a2b3c4d5e6f/800.avif"},
		{Cache: "e7/e7a82ee2493d05a7/1a2b3c4d5e6f/400sq.jpg"},
	}
	hashes := map[string]string{"800.avif": "244ad8cf", "400sq.jpg": "ac6fc20a"}
	namePublic("e7a82ee2493d05a7", derivs, hashes)

	want := []string{
		"photos/img/e7/e7a82ee2493d05a7/e7a82ee2493d05a7-800.244ad8cf.avif",
		"photos/img/e7/e7a82ee2493d05a7/e7a82ee2493d05a7-400sq.ac6fc20a.jpg",
	}
	for i, d := range derivs {
		if d.Public != want[i] {
			t.Errorf("public name %q, want %q", d.Public, want[i])
		}
		if !derivativeName.MatchString(d.Public) {
			t.Errorf("%q is a name assembly would refuse", d.Public)
		}
	}
}

func rightsPhoto(creator, rights string) Photo {
	photo := Photo{ID: "ab12cd34ef56ab78", Source: "x.jpg"}
	w, h := 400, 300
	photo.File.Width, photo.File.Height = &w, &h
	if creator != "" {
		photo.Rights.Creator = &creator
	}
	if rights != "" {
		photo.Rights.Rights = &rights
	}
	return photo
}

func TestRenderKeyFollowsWhatIsStamped(t *testing.T) {
	// F-16 puts creator and rights into every derivative, so a JPEG whose rights
	// change must not be served from the cache keyed by the old ones.
	const hash = "0123456789ab"
	key := func(creator, rights string) string {
		t.Helper()
		got, err := renderKeyFor(rightsPhoto(creator, rights), "x.jpg", hash, "")
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	if got := key("", ""); got != hash {
		t.Errorf("a photograph that stamps nothing has key %q, want the settings hash %q", got, hash)
	}
	seen := map[string]string{}
	for _, c := range []struct{ name, creator, rights string }{
		{"creator", "A. Photographer", ""},
		{"rights", "", "(c) 2024"},
		{"both", "A. Photographer", "(c) 2024"},
		{"changed rights", "A. Photographer", "(c) 2025"},
		{"changed creator", "B. Photographer", "(c) 2024"},
	} {
		got := key(c.creator, c.rights)
		if got == hash {
			t.Errorf("%s: key is the settings hash, so the rights are not part of it", c.name)
		}
		if other, dup := seen[got]; dup {
			t.Errorf("%s and %s share cache key %s", c.name, other, got)
		}
		seen[got] = c.name
	}

	// The two fields are separate: "ab" + "c" is not "a" + "bc".
	if key("ab", "c") == key("a", "bc") {
		t.Error("creator and rights run together in the key")
	}
}

func TestRenderKeyOfARawStillFollowsItsSidecar(t *testing.T) {
	library := t.TempDir()
	raw := filepath.Join(library, "x.orf")
	write(t, raw, "raw")
	write(t, raw+".xmp", "one")
	photo := rightsPhoto("", "")
	photo.Source = "x.orf"

	first, err := renderKeyFor(photo, raw, "0123456789ab", "")
	if err != nil {
		t.Fatal(err)
	}
	write(t, raw+".xmp", "two")
	second, err := renderKeyFor(photo, raw, "0123456789ab", "")
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Error("editing a RAW's sidecar left its cache key as it was")
	}
	if err := os.Remove(raw + ".xmp"); err != nil {
		t.Fatal(err)
	}
	if _, err := renderKeyFor(photo, raw, "0123456789ab", ""); err == nil {
		t.Error("a RAW without a sidecar has no development to key on, and must say so")
	}
}

func TestDarktableKeysOnlyTheRAWs(t *testing.T) {
	// F-2, F-4: darktable develops RAWs and nothing else. Its version in the
	// shared hash re-rendered every JPEG in the library the day a first RAW
	// arrived, and again with each darktable upgrade.
	library := t.TempDir()
	raw := filepath.Join(library, "x.orf")
	write(t, raw, "raw")
	write(t, raw+".xmp", "edit")
	rawPhoto := rightsPhoto("", "")
	rawPhoto.Source = "x.orf"
	jpeg := rightsPhoto("A. Photographer", "")

	jpegKey := func(darktable string) string {
		t.Helper()
		key, err := renderKeyFor(jpeg, "x.jpg", "0123456789ab", darktable)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	rawKey := func(darktable string) string {
		t.Helper()
		key, err := renderKeyFor(rawPhoto, raw, "0123456789ab", darktable)
		if err != nil {
			t.Fatal(err)
		}
		return key
	}
	if jpegKey("") != jpegKey("5.0.1") || jpegKey("5.0.1") != jpegKey("5.2.0") {
		t.Error("a JPEG's cache key moves with darktable, which never touches it")
	}
	if rawKey("5.0.1") == rawKey("5.2.0") {
		t.Error("a RAW's cache key ignores the darktable that develops it")
	}

}

func TestDeriveRendersAgainWhenAJPEGsRightsChange(t *testing.T) {
	// A complete cache entry is served without rendering. The entry's key must
	// therefore change when the rights do, or the old copyright line outlives
	// its correction under a name a host may cache forever.
	cfg := defaultConfig()
	cfg.Derivatives.Widths = []int{200, 400}
	cfg.Derivatives.SquareWidths = []int{200}
	cfg.Derivatives.Formats = []string{"jpeg"}

	library, cache := t.TempDir(), t.TempDir()
	const hash = "0123456789ab"
	before := rightsPhoto("A. Photographer", "(c) 2024")

	key, err := renderKeyFor(before, filepath.Join(library, before.Source), hash, "")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(cache, before.ID[:2], before.ID, key)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"200.jpg", "400.jpg", "200sq.jpg"} {
		write(t, filepath.Join(dir, name), "rendered")
	}
	write(t, filepath.Join(dir, "meta.json"), `{
	  "dims": {"200.jpg": [200, 150], "400.jpg": [400, 300], "200sq.jpg": [200, 200]},
	  "tone": "#aabbcc",
	  "hashes": {"200.jpg": "00000001", "400.jpg": "00000002", "200sq.jpg": "00000003"}
	}`)

	_, _, fresh, err := derivePhoto(before, library, cache, hash, "", cfg, t.TempDir())
	if err != nil || fresh {
		t.Fatalf("an unchanged photograph should come from the cache: fresh=%v err=%v", fresh, err)
	}

	after := rightsPhoto("A. Photographer", "(c) 2025")
	_, _, fresh, err = derivePhoto(after, library, cache, hash, "", cfg, t.TempDir())
	// Without ImageMagick the render itself fails, which is as good a proof as
	// a render: what must not happen is a quiet cache hit.
	if err == nil && !fresh {
		t.Error("corrected rights were served from the cache entry stamped with the old ones")
	}
}

func TestDeriveRefusesFewerThanOneJob(t *testing.T) {
	// With no slot to hand out, every photograph waited for one and Go
	// stopped the program with "all goroutines are asleep"; -1 panicked.
	for _, jobs := range []string{"0", "-1"} {
		message := catchFail(t, func() { runDerive([]string{"--jobs", jobs}) })
		if !strings.Contains(message, "--jobs must be at least 1") {
			t.Errorf("--jobs %s gave %q", jobs, message)
		}
	}
}

func TestDeriveFailsThroughFailNamingThePhotograph(t *testing.T) {
	// A render failure went to os.Exit directly, which no test can survive,
	// so the path that stops a build over a broken original went unexercised.
	requireTools(t, "magick", "exiftool")
	library, target := t.TempDir(), t.TempDir()
	width, height := 900, 600
	doc := Document{Photos: []Photo{{
		ID: "0123456789abcdef", Source: "2024/missing.jpg", Published: true,
		File: FileInfo{Width: &width, Height: &height},
	}}}
	data, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	index := filepath.Join(target, "index.json")
	write(t, index, string(data))

	// captured restores the output level, which -q would otherwise leave set
	// for every test after this one.
	var message string
	captured(t, normal, func() {
		message = catchFail(t, func() {
			runDerive([]string{"-q", "--index", index, "--library", library,
				"--cache", filepath.Join(target, "cache"), "--manifest", filepath.Join(target, "derivatives.json")})
		})
	})
	if !strings.Contains(message, "1 photo(s) failed to render") || !strings.Contains(message, "2024/missing.jpg") {
		t.Errorf("a photograph that cannot render gave %q", message)
	}
}

func TestARawIsDevelopedLargeEnoughForItsSquares(t *testing.T) {
	// F-5: nothing is upscaled. darktable used to develop to the largest
	// width alone, and a panorama's short edge then fell below its squares.
	defaults := defaultConfig().Derivatives
	cases := []struct {
		name            string
		long, short     int
		widths, squares []int
		want            int
	}{
		{"3:2 with the default ladder", 6000, 4000, defaults.Widths, defaults.SquareWidths, 2400},
		{"8:1 panorama", 12000, 1500, defaults.Widths, defaults.SquareWidths, 3200},
		{"small widths, large squares", 6000, 4000, []int{400}, []int{400}, 600},
		{"never past the original", 1000, 100, []int{200}, []int{400}, 1000},
	}
	for _, c := range cases {
		sizes, squares := ladder(c.widths, c.long), ladder(c.squares, c.short)
		got := rawDevelopBound(c.long, c.short, sizes, squares)
		if got != c.want {
			t.Errorf("%s: developed to %d, want %d", c.name, got, c.want)
		}
		// The short edge at that bound covers every square cut from it.
		if short := got * c.short / c.long; largest(squares) > short && got < c.long {
			t.Errorf("%s: short edge %d is below the %d square", c.name, short, largest(squares))
		}
	}
}

func TestAPhotographIsPublishedUpright(t *testing.T) {
	// F-4: a camera saves a portrait unrotated, with an EXIF Orientation
	// saying how to turn it; -strip used to drop the tag and publish the
	// photograph on its side.
	requireTools(t, "magick", "exiftool")
	dir := t.TempDir()
	source := filepath.Join(dir, "portrait.jpg")
	if out, err := exec.Command("magick", "-size", "60x40", "xc:rgb(100,150,200)", source).CombinedOutput(); err != nil {
		t.Fatalf("magick: %v: %s", err, out)
	}
	if out, err := exec.Command("exiftool", "-q", "-overwrite_original", "-Orientation#=6", source).CombinedOutput(); err != nil {
		t.Fatalf("exiftool: %v: %s", err, out)
	}
	profile, err := writeProfile(dir)
	if err != nil {
		t.Fatal(err)
	}

	w, h, err := encode(source, profile, filepath.Join(dir, "out.jpg"), 60, 82)
	if err != nil {
		t.Fatal(err)
	}
	if w != 40 || h != 60 {
		t.Errorf("a 60x40 original turned by 90 degrees renders %dx%d, want 40x60", w, h)
	}

	// The index says so too: exiftool prints the turn, and the photograph is
	// recorded as it is shown.
	out, err := exec.Command("exiftool", "-json", "-G0", "-EXIF:Orientation", source).Output()
	if err != nil {
		t.Fatal(err)
	}
	var read []map[string]any
	if err := json.Unmarshal(out, &read); err != nil || len(read) != 1 {
		t.Fatalf("cannot read exiftool's output %s: %v", out, err)
	}
	if !turnedOnItsSide(read[0]) {
		t.Errorf("Orientation %v is not seen as a quarter turn", read[0]["EXIF:Orientation"])
	}
}

func TestOnlyAQuarterTurnSwapsTheSides(t *testing.T) {
	for orientation, want := range map[string]bool{
		"Horizontal (normal)": false, "Mirror horizontal": false, "Rotate 180": false,
		"Mirror vertical": false, "Mirror horizontal and rotate 270 CW": true,
		"Rotate 90 CW": true, "Mirror horizontal and rotate 90 CW": true, "Rotate 270 CW": true,
	} {
		if got := turnedOnItsSide(map[string]any{"EXIF:Orientation": orientation}); got != want {
			t.Errorf("%q: turned on its side = %v, want %v", orientation, got, want)
		}
	}
	if turnedOnItsSide(map[string]any{}) {
		t.Error("a photograph without an Orientation is turned on its side")
	}
}

func TestAWideGamutOriginalIsConvertedToSRGB(t *testing.T) {
	// -strip removes the colour profile, and a browser takes an untagged image
	// for sRGB. An Adobe RGB original therefore came out dull unless its pixels
	// were converted first. An untagged original is sRGB already: unchanged.
	requireTools(t, "magick")
	dir := t.TempDir()
	profile, err := writeProfile(dir)
	if err != nil {
		t.Fatal(err)
	}
	untagged := filepath.Join(dir, "srgb.png")
	tagged := filepath.Join(dir, "adobe.png")
	if out, err := exec.Command("magick", "-size", "8x8", "xc:rgb(40,160,90)", untagged).CombinedOutput(); err != nil {
		t.Fatalf("magick: %v: %s", err, out)
	}
	adobe, err := filepath.Abs("../../testdata/profiles/adobe-rgb-compat.icc")
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("magick", untagged, "-profile", adobe, tagged).CombinedOutput(); err != nil {
		t.Fatalf("magick: %v: %s", err, out)
	}

	plain, err := averageTone(untagged, profile)
	if err != nil {
		t.Fatal(err)
	}
	if plain != "#28a05a" {
		t.Errorf("an untagged original's tone is %s, want its own #28a05a", plain)
	}
	converted, err := averageTone(tagged, profile)
	if err != nil {
		t.Fatal(err)
	}
	if converted == plain {
		t.Errorf("the same numbers in Adobe RGB and in sRGB render alike, %s: nothing was converted", converted)
	}
}
