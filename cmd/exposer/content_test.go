package main

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestFocalLengthReadsBothSpellings(t *testing.T) {
	cases := []struct {
		name string
		want float64
		ok   bool
	}{
		{"TEST 12-40mm F2.8", 12, true},      // a zoom sits at its wide end
		{"OLYMPUS M.75mm F1.8", 75, true},    // the "M." prefix is not a decimal
		{"7.5mm f3.5", 7.5, true},            // fractional focal length
		{"LUMIX G VARIO 7-14/F4.0", 7, true}, // no "mm" at all: Panasonic's form
		{"LUMIX G 20/F1.7", 20, true},        //
		{"500mm", 500, true},                 //
		{"M.300mm F4.0 + MC-20", 300, true},  // a teleconverter in the name
		{"45-150mm f4.0-5.6", 45, true},      // the aperture range is not a focal
		{"TESTCAM A1", 0, false},             // a body, not a lens
		{"Some Prime f/1.4", 0, false},       // an aperture alone never counts
	}
	for _, c := range cases {
		got, ok := focalLength(c.name)
		if ok != c.ok || got != c.want {
			t.Errorf("focalLength(%q) = %v, %v; want %v, %v", c.name, got, ok, c.want, c.ok)
		}
	}
}

func TestGearOrderPutsCamerasFirstThenFocalLength(t *testing.T) {
	titles := map[string]string{
		"c1": "TESTCAM B2", "c2": "TESTCAM A1",
		"l1": "TEST 12-40mm F2.8", "l2": "TEST 7-14/F4.0",
		"l3": "TEST 45mm F1.8", "l4": "Mystery Glass",
	}
	kinds := map[string]string{
		"c1": gearCamera, "c2": gearCamera,
		"l1": gearLens, "l2": gearLens, "l3": gearLens, "l4": gearLens,
	}
	gear := map[string]bool{"c1": true, "c2": true, "l1": true, "l2": true, "l3": true, "l4": true}

	got := gearOrder([]string{"l3", "c1", "l4", "l1", "c2", "l2"}, gear, kinds, titles)
	want := []string{
		"c2", "c1", // cameras, alphabetical by title
		"l2", "l1", "l3", // 7, 12, 45
		"l4", // no focal length in the name: last
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("gearOrder = %v, want %v", got, want)
	}
}

func TestGearOrderDropsWhatIsNotGear(t *testing.T) {
	got := gearOrder([]string{"subject-street", "c1"},
		map[string]bool{"c1": true},
		map[string]string{"c1": gearCamera},
		map[string]string{"c1": "TESTCAM A1"})
	if !reflect.DeepEqual(got, []string{"c1"}) {
		t.Errorf("gearOrder = %v, want only the gear tag", got)
	}
}

func TestListingKindAnswersHalfTheReachabilityQuestion(t *testing.T) {
	cases := []struct{ path, want string }{
		{"photos/timeline", "timeline"},
		{"photos/2024", "timeline"},
		{"photos/2024/03", "timeline"},
		{"photos/albums/harbour", "other"},
		{"photos/locations/norway", "other"},
		{"photos/tags/subject-street", "other"},
		// A scoped page links to its neighbours; counting it would let one
		// photograph vouch for the next.
		{"photos/albums/harbour/abc123", ""},
		{"photos/2024/03/abc123", ""},
		// These hold every photograph, so letting them answer is vacuous.
		{"photos/all", ""},
		{"photos/tags/gear-camera-testcam-a1", ""},
		{"photos/gear", ""},
		{"photos/p/abc123", ""},
		{"photos", ""},
		{"", ""},
	}
	for _, c := range cases {
		if got := listingKind(c.path); got != c.want {
			t.Errorf("listingKind(%q) = %q, want %q", c.path, got, c.want)
		}
	}
}

func TestAlbumYearsCollapsesASingleYear(t *testing.T) {
	year := func(s string) *string { return &s }
	if got := albumYears(Album{FirstYear: year("2024"), LastYear: year("2024")}); got != "2024" {
		t.Errorf("albumYears = %q, want %q", got, "2024")
	}
	if got := albumYears(Album{FirstYear: year("2023"), LastYear: year("2025")}); got != "2023–2025" {
		t.Errorf("albumYears = %q, want a range", got)
	}
	if got := albumYears(Album{}); got != "" {
		t.Errorf("albumYears = %q, want empty for an album with no dated photographs", got)
	}
}

func TestReversedAndWithout(t *testing.T) {
	in := []string{"a", "b", "c"}
	if got := reversed(in); !reflect.DeepEqual(got, []string{"c", "b", "a"}) {
		t.Errorf("reversed = %v", got)
	}
	if !reflect.DeepEqual(in, []string{"a", "b", "c"}) {
		t.Errorf("reversed modified its input: %v", in)
	}
	got := without([]string{"a", "gear-camera-x", "b"}, map[string]bool{"gear-camera-x": true})
	if !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Errorf("without = %v", got)
	}
}

func TestSplitFrontMatter(t *testing.T) {
	meta, body := splitFrontMatter("---\ntitle: About\nmenu: true\n---\n\nSome prose.\n")
	if meta.Title != "About" || !meta.Menu {
		t.Errorf("meta = %+v", meta)
	}
	if strings.TrimSpace(body) != "Some prose." {
		t.Errorf("body = %q", body)
	}

	// A file with no front matter is all body, not an error.
	meta, body = splitFrontMatter("Just prose.\n")
	if meta.Title != "" || strings.TrimSpace(body) != "Just prose." {
		t.Errorf("meta = %+v, body = %q", meta, body)
	}
}

func TestGearDescriptionIsOptional(t *testing.T) {
	dir := t.TempDir()
	if got := gearDescription(dir, "testcam-a1"); got != "" {
		t.Errorf("a library with no gear directory returned %q", got)
	}

	gear := filepath.Join(dir, libraryData, "gear")
	if err := os.MkdirAll(gear, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(gear, "testcam-a1.md"), "---\ntitle: ignored\n---\n\nThe body.\n")
	if got := gearDescription(dir, "testcam-a1"); got != "The body." {
		t.Errorf("gearDescription = %q, want the body with its front matter stripped", got)
	}
}

func TestCheckGearDescriptionsRefusesAFileNamingNothing(t *testing.T) {
	dir := t.TempDir()
	gear := filepath.Join(dir, libraryData, "gear")
	if err := os.MkdirAll(gear, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(gear, "testcam-a1.md"), "Fine.\n")
	write(t, filepath.Join(gear, "nonexistent.md"), "Names no camera and no lens.\n")

	known := map[string]string{"testcam-a1": "gear-camera-testcam-a1"}
	message := catchFail(t, func() { checkGearDescriptions(dir, known) })
	if !strings.Contains(message, "nonexistent") || !strings.Contains(message, "camera or lens") {
		t.Errorf("fail() said %q, want it to name the file and the requirement", message)
	}

	// With every file matched, it says nothing.
	known["nonexistent"] = "gear-lens-nonexistent"
	if message := catchFail(t, func() { checkGearDescriptions(dir, known) }); message != "" {
		t.Errorf("fail() said %q for a library whose gear files all match", message)
	}
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestTagIndexSamplesTheNewestAndSkipsGear(t *testing.T) {
	// F-26: eleven at most, newest first, and never a gear tag -- those have
	// their own page (F-24) and are derived rather than curated (R-15).
	many := make([]string, 0, 13)
	for i := 0; i < 13; i++ {
		many = append(many, fmt.Sprintf("id%02d", i))
	}
	byTag := map[string][]string{
		"subject-street":      many,
		"places-harbour":      {"a", "b"},
		"gear-camera-testcam": many,
	}
	gear := map[string]bool{"gear-camera-testcam": true}
	titles := map[string]string{
		"subject-street": "Subject » Street", "places-harbour": "Places » Harbour",
	}

	got := tagIndex(byTag, gear, titles, t.TempDir())
	if len(got) != 2 {
		t.Fatalf("tagIndex returned %d sections, want the 2 curated tags", len(got))
	}
	if got[0]["slug"] != "places-harbour" || got[1]["slug"] != "subject-street" {
		t.Errorf("sections are out of slug order: %v, %v", got[0]["slug"], got[1]["slug"])
	}
	if got[0]["title"] != "Places » Harbour" {
		t.Errorf("title = %v, want the full path", got[0]["title"])
	}

	// The small tag is whole, so the template offers no way past it.
	if ids := got[0]["ids"].([]string); len(ids) != 2 || got[0]["total"].(int) != 2 {
		t.Errorf("the two-photograph tag came back as %v of %v", ids, got[0]["total"])
	}
	// The large one is cut to eleven and still reports all thirteen.
	ids := got[1]["ids"].([]string)
	if len(ids) != tagSectionSample {
		t.Fatalf("sampled %d photographs, want %d", len(ids), tagSectionSample)
	}
	if got[1]["total"].(int) != 13 {
		t.Errorf("total = %v, want 13 -- the count is of the tag, not the sample", got[1]["total"])
	}
	if ids[0] != "id12" {
		t.Errorf("the sample starts at %q, want the newest photograph", ids[0])
	}
}

func TestHugoConfigCarriesTheExposerVersion(t *testing.T) {
	// D-10: the footer credits the exposer that built the site, so the
	// version has to reach the templates as a site parameter.
	path := filepath.Join(t.TempDir(), "hugo.toml")
	writeHugoConfig(path, config{Title: "A Library"}, "v9.9.9")
	if body := readFile(t, path); !strings.Contains(body, `exposerVersion = "v9.9.9"`) {
		t.Errorf("the generated hugo.toml carries no version:\n%s", body)
	}

	// An unstamped binary writes the key empty rather than a placeholder the
	// footer would print.
	writeHugoConfig(path, config{Title: "A Library"}, "")
	if body := readFile(t, path); !strings.Contains(body, `exposerVersion = ""`) {
		t.Errorf("the generated hugo.toml should carry an empty version:\n%s", body)
	}
}

// locationPageTitle builds the pages for one published photograph at a place
// and returns the title of that place's listing.
func locationPageTitle(t *testing.T, loc Location) string {
	t.Helper()
	photo := Photo{ID: "a1b2c3d4e5f60718", Published: true, Locations: []string{loc.Slug}}
	captured := "2024-03-02T09:00:00"
	photo.CapturedAt = &captured
	doc := Document{Photos: []Photo{photo}, Locations: []Location{loc}}
	renders := map[string]renderPhoto{photo.ID: {ID: photo.ID, CapturedAt: captured, Year: "2024", Month: "03",
		Locations: placeRefs(photo.Locations, map[string]string{loc.Slug: loc.Title})}}

	pages := buildPages(doc, []Photo{photo}, renders, defaultConfig(), t.TempDir())
	want := filepath.Join("photos", "locations", loc.Slug, "_index.md")
	for _, p := range pages {
		if p.path == want {
			return p.title
		}
	}
	t.Fatalf("no page at %s", want)
	return ""
}

func TestLocationPageIsTitledFromItsFile(t *testing.T) {
	// F-8a: "with the title and description from its R-10 file". The title was
	// read into the index and then never used; the page said the path instead.
	declared := Location{Slug: "norway-bergen", Path: []string{"Norway", "Bergen"}, Title: "Bergen, on the west coast"}
	if got := locationPageTitle(t, declared); got != "Bergen, on the west coast" {
		t.Errorf("a place with a title in its file is headed %q", got)
	}

	// A place nobody describes is still named by its hierarchy (R-6).
	undeclared := Location{Slug: "norway-oslo", Path: []string{"Norway", "Oslo"}, Title: "Norway » Oslo"}
	if got := locationPageTitle(t, undeclared); got != "Norway » Oslo" {
		t.Errorf("a place without a file is headed %q, want its hierarchy", got)
	}
}

func TestPhotoShapeIsNeverTheSquareCrop(t *testing.T) {
	// D-7: the page lays a photograph out by its own shape. A 450x600 portrait
	// gets 400.jpg at 300x400 and 400sq.jpg at 400x400; the square is the
	// widest JPEG, and was taken for the photograph's shape.
	derivs := []derivative{
		{Width: 150, Height: 200, Format: "jpeg"},
		{Width: 300, Height: 400, Format: "jpeg"},
		{Width: 200, Height: 200, Format: "jpeg", Square: true},
		{Width: 400, Height: 400, Format: "jpeg", Square: true},
		{Width: 300, Height: 400, Format: "avif"},
		{Width: 400, Height: 400, Format: "avif", Square: true},
	}
	got := toRenderPhoto(Photo{ID: "0123456789abcdef"}, derivs, "#000000", nil, nil)
	if got.Width != 300 || got.Height != 400 {
		t.Errorf("a 450x600 portrait is laid out at %dx%d, want 300x400", got.Width, got.Height)
	}
}

func TestDerivativeOrderIgnoresTheManifestsOrder(t *testing.T) {
	// F-3: a landscape's 400.jpg and 400sq.jpg are both 400 wide, and which
	// comes first must not depend on the order they arrived in.
	plain := derivative{Width: 400, Height: 267, Format: "jpeg", Public: "plain"}
	square := derivative{Width: 400, Height: 400, Format: "jpeg", Public: "square", Square: true}
	a := toRenderPhoto(Photo{ID: "0123456789abcdef"}, []derivative{plain, square}, "", nil, nil)
	b := toRenderPhoto(Photo{ID: "0123456789abcdef"}, []derivative{square, plain}, "", nil, nil)
	if !reflect.DeepEqual(a.Derivatives, b.Derivatives) {
		t.Errorf("order depends on input: %v against %v", a.Derivatives, b.Derivatives)
	}
	if a.Width != 400 || a.Height != 267 {
		t.Errorf("a 600x400 landscape is laid out at %dx%d, want 400x267", a.Width, a.Height)
	}
}

func TestGearDescriptionsAreCheckedWithoutAnyGear(t *testing.T) {
	// R-17 holds for a library of scans too: with no camera or lens on any
	// published photograph there is no gear page, but a file describing gear
	// still names nothing.
	library := t.TempDir()
	gear := filepath.Join(library, libraryData, "gear")
	if err := os.MkdirAll(gear, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(gear, "nonexistent.md"), "Names no camera and no lens.\n")

	photo := Photo{ID: "a1b2c3d4e5f60718", Published: true}
	captured := "2024-03-02T09:00:00"
	photo.CapturedAt = &captured
	renders := map[string]renderPhoto{photo.ID: {ID: photo.ID, CapturedAt: captured, Year: "2024", Month: "03"}}

	message := catchFail(t, func() {
		buildPages(Document{Photos: []Photo{photo}}, []Photo{photo}, renders, defaultConfig(), library)
	})
	if !strings.Contains(message, "nonexistent") || !strings.Contains(message, "camera or lens") {
		t.Errorf("fail() said %q, want it to name the file and the requirement", message)
	}
}
