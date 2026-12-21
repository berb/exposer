package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// catchFail runs body with fail() replaced, so a test can reach the paths that
// end the build. It returns what fail was called with, or "" if it was not.
// The return is named on purpose: fail panics to stop the code under test where
// the real one would have exited, so the value has to survive the unwind.
func catchFail(t *testing.T, body func()) (message string) {
	t.Helper()
	original := fail
	fail = func(format string, args ...any) {
		message = fmt.Sprintf(format, args...)
		panic(sentinel{})
	}
	defer func() {
		fail = original
		if r := recover(); r != nil {
			if _, ours := r.(sentinel); !ours {
				panic(r)
			}
		}
	}()
	body()
	return message
}

type sentinel struct{}

func TestSlugify(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"Harbour", "harbour"},
		{"Ulm & Neu-Ulm", "ulm-neu-ulm"},
		{"OLYMPUS M.12-40mm F2.8", "olympus-m-12-40mm-f2-8"},
		{"Black/White", "black-white"},
		{"  spaced  out  ", "spaced-out"},
		{"Ärger", "aerger"},
	} {
		if got := slugify(c.in); got != c.want {
			t.Errorf("slugify(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestSlugifyIsStableUnderRepetition(t *testing.T) {
	// A slug fed back in must not change: URLs are built from these (F-3).
	for _, in := range []string{"Places|Harbour", "TEST 7-14/F4.0", "Norway|Bergen"} {
		once := slugify(in)
		if twice := slugify(once); twice != once {
			t.Errorf("slugify(%q) = %q, but slugify(%q) = %q", in, once, once, twice)
		}
	}
}

func TestClassifyTagsSplitsTheNamespaces(t *testing.T) {
	albums, locations, display := classifyTags([]string{
		"Album|Harbour",
		"Location|Norway|Bergen",
		"Subject|Street",
		"darktable|exported", // R-7: workflow, never displayed
		"todo",               // R-7: un-namespaced, never displayed
		"Album|Harbour",      // repeated: deduplicated
	})
	if want := []string{"Harbour"}; !reflect.DeepEqual(albums, want) {
		t.Errorf("albums = %v, want %v", albums, want)
	}
	if want := [][]string{{"Norway", "Bergen"}}; !reflect.DeepEqual(locations, want) {
		t.Errorf("locations = %v, want %v", locations, want)
	}
	if want := [][]string{{"Subject", "Street"}}; !reflect.DeepEqual(display, want) {
		t.Errorf("display = %v, want %v", display, want)
	}
}

func TestClassifyTagsKeepsOutputSorted(t *testing.T) {
	// The index must not depend on the order exiftool happened to return (F-3).
	_, _, display := classifyTags([]string{"Subject|Zebra", "Subject|Apple", "Places|Harbour"})
	want := [][]string{{"Places", "Harbour"}, {"Subject", "Apple"}, {"Subject", "Zebra"}}
	if !reflect.DeepEqual(display, want) {
		t.Errorf("display = %v, want %v", display, want)
	}
}

func TestWithGearTagsAddsKindAndDeduplicates(t *testing.T) {
	model, lens := "TESTCAM A1", "TEST 12-40mm F2.8"
	display := withGearTags(nil,
		gearKind{gearCamera, &model},
		gearKind{gearLens, &lens},
		gearKind{gearCamera, &model}) // same body twice
	want := [][]string{
		{"Gear", "Camera", "TESTCAM A1"},
		{"Gear", "Lens", "TEST 12-40mm F2.8"},
	}
	if !reflect.DeepEqual(display, want) {
		t.Errorf("display = %v, want %v", display, want)
	}
}

func TestWithGearTagsIgnoresEmptyValues(t *testing.T) {
	// A scanned print has no camera in EXIF, and must not grow a blank tag.
	blank := "   "
	if got := withGearTags(nil, gearKind{gearCamera, nil}, gearKind{gearLens, &blank}); len(got) != 0 {
		t.Errorf("display = %v, want none", got)
	}
}

func TestValidateContract(t *testing.T) {
	taken := "2024-03-04T07:12:00"
	base := func() Photo {
		return Photo{CapturedAt: &taken, curatedTags: 1}
	}
	if problems := validateContract(base()); len(problems) != 0 {
		t.Errorf("a complete photo reported %v", problems)
	}

	undated := base()
	undated.CapturedAt = nil
	if got := validateContract(undated); len(got) != 1 || got[0] != "no capture date" {
		t.Errorf("undated photo reported %v", got)
	}

	orphan := base()
	orphan.curatedTags = 0
	if got := validateContract(orphan); len(got) != 1 || got[0] != "no tags, album or location" {
		t.Errorf("orphan reported %v", got)
	}

	// R-8 counts gear tags for nothing: nearly every photograph has a camera,
	// so letting them answer would make the check vacuous.
	gearOnly := orphan
	gearOnly.Tags = []Tag{{Slug: "gear-camera-testcam-a1", Path: []string{"Gear", "Camera", "TESTCAM A1"}}}
	if got := validateContract(gearOnly); len(got) != 1 {
		t.Errorf("gear-only photo reported %v, want the same one problem", got)
	}

	// An album alone is a way to be found, and so is a place.
	byAlbum := orphan
	byAlbum.Albums = []string{"harbour"}
	if got := validateContract(byAlbum); len(got) != 0 {
		t.Errorf("photo in an album reported %v", got)
	}
	byPlace := orphan
	byPlace.Locations = []string{"norway"}
	if got := validateContract(byPlace); len(got) != 0 {
		t.Errorf("photo with a place reported %v", got)
	}
}

func TestDedupeOriginalsCollapsesIdenticalCuration(t *testing.T) {
	taken := "2024-03-04T07:12:00"
	title := "Lamp"
	photo := func(source string) Photo {
		return Photo{
			Source: source, Published: true, Rating: 4, Title: &title, CapturedAt: &taken,
			File: FileInfo{SHA256: "abc123"},
		}
	}
	kept, collapsed := dedupeOriginals([]Photo{photo("inbox/copy.jpg"), photo("2023/11/lamp.jpg")})
	if collapsed != 1 {
		t.Fatalf("collapsed = %d, want 1", collapsed)
	}
	if len(kept) != 1 {
		t.Fatalf("kept %d photos, want 1", len(kept))
	}
	// The survivor is chosen by path so the index does not depend on walk order.
	if kept[0].Source != "2023/11/lamp.jpg" {
		t.Errorf("kept %q, want the first path in sort order", kept[0].Source)
	}
}

func TestDedupeOriginalsRefusesConflictingCuration(t *testing.T) {
	taken := "2024-03-04T07:12:00"
	first, second := "First", "Second"
	message := catchFail(t, func() {
		dedupeOriginals([]Photo{
			{Source: "a.jpg", Rating: 4, Title: &first, CapturedAt: &taken, File: FileInfo{SHA256: "dup"}},
			{Source: "b.jpg", Rating: 5, Title: &second, CapturedAt: &taken, File: FileInfo{SHA256: "dup"}},
		})
	})
	if !strings.Contains(message, "different metadata") {
		t.Errorf("fail() said %q, want it to mention the disagreement", message)
	}
}

func TestCompareSlicesOrdersHierarchies(t *testing.T) {
	// A parent sorts before its own child, and siblings alphabetically.
	cases := []struct {
		a, b []string
		want int
	}{
		{[]string{"Places"}, []string{"Places", "Harbour"}, -1},
		{[]string{"Places", "Apple"}, []string{"Places", "Harbour"}, -1},
		{[]string{"Places", "Harbour"}, []string{"Places", "Harbour"}, 0},
		{[]string{"Subject"}, []string{"Places"}, 1},
	}
	for _, c := range cases {
		if got := compareSlices(c.a, c.b); sign(got) != c.want {
			t.Errorf("compareSlices(%v, %v) = %d, want sign %d", c.a, c.b, got, c.want)
		}
	}
}

func sign(n int) int {
	switch {
	case n < 0:
		return -1
	case n > 0:
		return 1
	}
	return 0
}

func TestParseDateTimeRefusesWhatIsNotADate(t *testing.T) {
	// R-8: a date the index accepts travels into Hugo's front matter, which
	// refuses to parse an impossible one -- four stages away from the
	// photograph that caused it.
	good := map[string]string{
		"2024:03:04 05:06:07":       "2024-03-04T05:06:07", // EXIF writes colons
		"2024-03-04T05:06:07":       "2024-03-04T05:06:07", // XMP writes dashes
		"2024:03:04 05:06:07+02:00": "2024-03-04T05:06:07", // an offset is dropped
		"2024:03:04 05:06:07.25":    "2024-03-04T05:06:07", // and so is sub-second
		"2024:02:29 00:00:00":       "2024-02-29T00:00:00", // a leap day is a day
	}
	for source, want := range good {
		got := parseDateTime(&source)
		if got == nil || *got != want {
			t.Errorf("parseDateTime(%q) = %v, want %q", source, deref(got), want)
		}
	}

	for _, source := range []string{
		"0000:00:00 00:00:00", // a camera that lost its clock
		"2024:13:04 05:06:07", // no thirteenth month
		"2024:03:32 05:06:07", // no thirty-second day
		"2023:02:29 00:00:00", // 2023 was not a leap year
		"2024:03:04 25:00:00", // no twenty-fifth hour
		"not a date at all",
		"",
	} {
		if got := parseDateTime(&source); got != nil {
			t.Errorf("parseDateTime(%q) = %q, want nothing", source, *got)
		}
	}

	if got := parseDateTime(nil); got != nil {
		t.Errorf("parseDateTime(nil) = %q, want nothing", *got)
	}
}

func TestLocationTitleIsItsFilesOrItsHierarchy(t *testing.T) {
	// R-10: a place's file may carry a title. Without one, a place is named by
	// its whole hierarchy (R-6), not by its last level, so that two places that
	// share a leaf read differently in a list.
	library := t.TempDir()
	if err := os.MkdirAll(filepath.Join(library, libraryData, "locations"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(library, libraryData, "locations", "norway-bergen.yaml"),
		"tag: \"Location|Norway|Bergen\"\ntitle: Bergen, on the west coast\n")
	paths := [][]string{{"Norway", "Bergen"}, {"Norway", "Oslo"}, {"Germany", "Oslo"}}
	photo := Photo{Published: true, locationPaths: paths}

	titles := map[string]string{}
	for _, loc := range loadLocations(library, []Photo{photo}) {
		titles[loc.Slug] = loc.Title
	}
	for slug, want := range map[string]string{
		"norway-bergen": "Bergen, on the west coast",
		"norway-oslo":   "Norway » Oslo",
		"germany-oslo":  "Germany » Oslo",
		"norway":        "Norway",
	} {
		if titles[slug] != want {
			t.Errorf("location %s is titled %q, want %q", slug, titles[slug], want)
		}
	}
}

func publishedWithAlbums(id string, albums ...string) Photo {
	return Photo{ID: id, Published: true, albumTags: albums}
}

func TestAlbumWithNoAddressFailsTheBuild(t *testing.T) {
	// "東京" has no ASCII letter, so its slug is empty and its page would be
	// written to photos/albums/_index.md, over the album index.
	message := catchFail(t, func() {
		loadAlbums(t.TempDir(), []Photo{publishedWithAlbums("a1", "東京")})
	})
	if !strings.Contains(message, "東京") || !strings.Contains(message, "no letters or digits") {
		t.Errorf("failed with %q, want it to name the album and say it has no address", message)
	}
}

func TestAlbumsSharingASlugFailTheBuild(t *testing.T) {
	// An umlaut and the ASCII spelling of it are one address: Allgäu is
	// allgaeu, and so is Allgaeu.
	message := catchFail(t, func() {
		loadAlbums(t.TempDir(), []Photo{
			publishedWithAlbums("a1", "Allgäu"),
			publishedWithAlbums("a2", "Allgaeu"),
		})
	})
	for _, want := range []string{"Allgäu", "Allgaeu", `"allgaeu"`} {
		if !strings.Contains(message, want) {
			t.Errorf("failed with %q, want it to mention %s", message, want)
		}
	}
}

func TestAlbumsNobodyPublishesNeedNoAddress(t *testing.T) {
	// An album of unpublished photographs has no page, so its slug is not
	// contended for: failing here would break libraries that build today.
	hidden := Photo{ID: "a1", Published: false, albumTags: []string{"東京"}}
	other := Photo{ID: "a2", Published: false, albumTags: []string{"Tokyo", "tokyo"}}
	if message := catchFail(t, func() { loadAlbums(t.TempDir(), []Photo{hidden, other}) }); message != "" {
		t.Errorf("an album with no published photograph failed the build: %s", message)
	}
}

func TestDistinctAlbumsPass(t *testing.T) {
	albums := loadAlbums(t.TempDir(), []Photo{
		publishedWithAlbums("a1", "Harbour", "Allgäu"),
		publishedWithAlbums("a2", "Harbour"),
	})
	if len(albums) != 2 {
		t.Fatalf("got %d albums, want 2", len(albums))
	}
}

func TestTagsSharingASlugFailTheBuild(t *testing.T) {
	tagged := func(published bool, paths ...[]string) Photo {
		photo := Photo{Published: published}
		for _, path := range paths {
			photo.Tags = append(photo.Tags, Tag{
				Slug: slugify(strings.Join(path, "-")), Path: path, Leaf: path[len(path)-1],
			})
		}
		return photo
	}

	// Places|Harbour Dock and Places|Harbour|Dock are both places-harbour-dock.
	message := catchFail(t, func() {
		applyTagSlugs([]Photo{
			tagged(true, []string{"Places", "Harbour Dock"}),
			tagged(true, []string{"Places", "Harbour", "Dock"}),
		}, nil)
	})
	if !strings.Contains(message, "Places|Harbour Dock") || !strings.Contains(message, "Places|Harbour|Dock") {
		t.Errorf("failed with %q, want it to name both tags", message)
	}

	// The same tag on many photographs is one tag.
	if message := catchFail(t, func() {
		applyTagSlugs([]Photo{
			tagged(true, []string{"Places", "Harbour"}),
			tagged(true, []string{"Places", "Harbour"}),
		}, nil)
	}); message != "" {
		t.Errorf("one tag on two photographs failed: %s", message)
	}

	// Nothing is written for a tag on unpublished photographs only.
	if message := catchFail(t, func() {
		applyTagSlugs([]Photo{
			tagged(true, []string{"Places", "Harbour Dock"}),
			tagged(false, []string{"Places", "Harbour", "Dock"}),
		}, nil)
	}); message != "" {
		t.Errorf("a tag on an unpublished photograph failed the build: %s", message)
	}

	// A tag with no slug would be written over the tags index.
	message = catchFail(t, func() {
		applyTagSlugs([]Photo{tagged(true, []string{"Москва"}, []string{"東京"})}, nil)
	})
	if !strings.Contains(message, "no letters or digits") {
		t.Errorf("failed with %q, want a tag with an empty slug refused", message)
	}
}

func TestLocationWithNoAddressFailsTheBuild(t *testing.T) {
	photo := Photo{Published: true, locationPaths: [][]string{{"日本"}}}
	message := catchFail(t, func() { loadLocations(t.TempDir(), []Photo{photo}) })
	if !strings.Contains(message, "日本") || !strings.Contains(message, "no letters or digits") {
		t.Errorf("failed with %q, want it to name the location and say it has no address", message)
	}
}

func TestAlbumCoverMustBePublished(t *testing.T) {
	// A cover is drawn from the photographs' derivatives, which exist only for
	// published ones; an unpublished cover left the album pointing at an image
	// the site does not contain.
	library := t.TempDir()
	albums := filepath.Join(library, libraryData, "albums")
	if err := os.MkdirAll(albums, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(albums, "harbour.yaml"),
		"tag: \"Album|Harbour\"\ncover: dawn.jpg\n")

	photos := func(dawnPublished bool) []Photo {
		return []Photo{
			{ID: "a1", Source: "2024/03/dawn.jpg", Published: dawnPublished, Rating: 3, albumTags: []string{"Harbour"}},
			{ID: "a2", Source: "2024/03/dusk.jpg", Published: true, Rating: 5, albumTags: []string{"Harbour"}},
		}
	}

	message := catchFail(t, func() { loadAlbums(library, photos(false)) })
	for _, want := range []string{"harbour.yaml", "dawn.jpg", "not published", "rating 3"} {
		if !strings.Contains(message, want) {
			t.Errorf("failed with %q, want it to mention %q", message, want)
		}
	}

	var got []Album
	if message := catchFail(t, func() { got = loadAlbums(library, photos(true)) }); message != "" {
		t.Fatalf("a published cover failed the build: %s", message)
	}
	if len(got) != 1 || got[0].Cover == nil || *got[0].Cover != "a1" {
		t.Errorf("the album's cover is %v, want a1", got)
	}
}

func TestSlugifySpellsOutALetterItCannotFold(t *testing.T) {
	// R-20: a letter NFKD leaves without an ASCII form used to vanish, and an
	// umlaut folded to the bare vowel. Both are spelled out now, as German,
	// Danish or Polish spells them with only ASCII to hand. A letter nothing
	// spells is still folded (å is a) or dropped (東京 has no slug at all).
	for name, want := range map[string]string{
		"Weißbier":       "weissbier",
		"Tromsø":         "tromsoe",
		"Łódź":           "lodz",
		"Œuvre":          "oeuvre",
		"Ænima":          "aenima",
		"Þingvellir":     "thingvellir",
		"Ngô Đình":       "ngo-dinh",
		"Allgäu":         "allgaeu",
		"Köln":           "koeln",
		"Zürich":         "zuerich",
		"Ulmer Münster":  "ulmer-muenster",
		"ÄÖÜ":            "aeoeue",
		"a\u0308":        "ae", // a sidecar may write the diaeresis apart
		"Århus":          "arhus",
		"Category|Mixed": "category-mixed",
		"東京":             "",
		"Москва":         "",
	} {
		if got := slugify(name); got != want {
			t.Errorf("slugify(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestADeclaredSlugMustLookLikeAGeneratedOne(t *testing.T) {
	// R-20: a declared address and a generated one cannot be told apart in a
	// URL, so the declared one has to have the same shape.
	for _, declared := range []string{"Tokyo", "to kyo", "-tokyo", "tokyo-", "tō", "tokyo--jp", "東京"} {
		message := catchFail(t, func() { slugFor("album", "東京", declared, "albums/tokyo.yaml") })
		if !strings.Contains(message, "is not a slug") {
			t.Errorf("slugFor accepted %q (said %q)", declared, message)
		}
	}
	for _, declared := range []string{"tokyo", "tokyo-jp", "x1", "2024-summer"} {
		if got := slugFor("album", "東京", declared, "albums/tokyo.yaml"); got != declared {
			t.Errorf("slugFor(%q) = %q, want it kept", declared, got)
		}
	}
}

func TestAnAlbumMaySayWhatItsAddressIs(t *testing.T) {
	// R-20: "東京" slugs to nothing, so the album has an address only because
	// its file declares one -- and R-3's file name follows that address.
	library := t.TempDir()
	albums := filepath.Join(library, libraryData, "albums")
	if err := os.MkdirAll(albums, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(albums, "tokyo.yaml"), "tag: \"Album|東京\"\nslug: tokyo\n")
	photos := []Photo{{ID: "a1", Published: true, Rating: 5, albumTags: []string{"東京"},
		Albums: []string{slugify("東京")}}}

	var got []Album
	if message := catchFail(t, func() { got = loadAlbums(library, photos) }); message != "" {
		t.Fatalf("a declared slug failed the build: %s", message)
	}
	if len(got) != 1 || got[0].Slug != "tokyo" {
		t.Fatalf("album slugs are %v, want one album at tokyo", got)
	}
	// The photograph has to carry the album's address, or it has an entry and
	// no page -- the bug R-3 already names.
	if len(photos[0].Albums) != 1 || photos[0].Albums[0] != "tokyo" {
		t.Errorf("the photograph's albums are %v, want [tokyo]", photos[0].Albums)
	}

	// The file is named for the address it declares, not for the tag's name.
	write(t, filepath.Join(albums, "tokyo.yaml"), "tag: \"Album|東京\"\nslug: tokyo-jp\n")
	message := catchFail(t, func() { loadAlbums(library, photos) })
	if !strings.Contains(message, "tokyo-jp.yaml") {
		t.Errorf("failed with %q, want it to name tokyo-jp.yaml", message)
	}
}

func TestAPlaceMaySayWhatItsAddressIs(t *testing.T) {
	library := t.TempDir()
	locations := filepath.Join(library, libraryData, "locations")
	if err := os.MkdirAll(locations, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(locations, "tokyo.yaml"),
		"tag: \"Location|日本|東京\"\nslug: tokyo\ntitle: Tokyo\n")
	// The parent, 日本, has no file and no address, and it gets a page too.
	photos := []Photo{{ID: "a1", Published: true, locationPaths: [][]string{{"日本", "東京"}}}}
	message := catchFail(t, func() { loadLocations(library, photos) })
	if !strings.Contains(message, "日本") || !strings.Contains(message, "location file") {
		t.Errorf("failed with %q, want the undeclared parent refused and the fix named", message)
	}

	write(t, filepath.Join(locations, "japan.yaml"), "tag: \"Location|日本\"\nslug: japan\n")
	var got []Location
	if message := catchFail(t, func() { got = loadLocations(library, photos) }); message != "" {
		t.Fatalf("declared slugs failed the build: %s", message)
	}
	slugs := []string{}
	for _, loc := range got {
		slugs = append(slugs, loc.Slug)
	}
	slices.Sort(slugs)
	if strings.Join(slugs, ",") != "japan,tokyo" {
		t.Errorf("place slugs are %v, want japan and tokyo", slugs)
	}
	if len(photos[0].Locations) != 1 || photos[0].Locations[0] != "tokyo" {
		t.Errorf("the photograph's places are %v, want [tokyo]", photos[0].Locations)
	}
}

func TestATagsAddressMayComeFromTheConfiguration(t *testing.T) {
	// A tag has no file of its own keyed by its name -- R-19's is named for the
	// slug -- so tag_slugs in the configuration is where its address lives.
	photo := func() Photo {
		return Photo{Published: true, Tags: []Tag{
			{Slug: slugify("東京"), Path: []string{"東京"}, Leaf: "東京"},
			{Slug: slugify("Harbour"), Path: []string{"Harbour"}, Leaf: "Harbour"},
		}}
	}

	photos := []Photo{photo()}
	if message := catchFail(t, func() {
		applyTagSlugs(photos, map[string]string{"東京": "tokyo"})
	}); message != "" {
		t.Fatalf("a declared tag slug failed the build: %s", message)
	}
	if photos[0].Tags[0].Slug != "tokyo" || photos[0].Tags[1].Slug != "harbour" {
		t.Errorf("tag slugs are %q and %q, want tokyo and harbour",
			photos[0].Tags[0].Slug, photos[0].Tags[1].Slug)
	}

	// Without it the build stops and says where to put the address.
	message := catchFail(t, func() { applyTagSlugs([]Photo{photo()}, nil) })
	if !strings.Contains(message, "tag_slugs") {
		t.Errorf("failed with %q, want it to name tag_slugs", message)
	}

	// A declared slug naming no tag is a typo, as an unused description is
	// (R-17, R-19).
	message = catchFail(t, func() {
		applyTagSlugs([]Photo{photo()}, map[string]string{
			"東京": "tokyo", "京都": "kyoto",
		})
	})
	if !strings.Contains(message, "京都") {
		t.Errorf("failed with %q, want the unused tag_slugs entry named", message)
	}

	// A tag whose own level is non-Latin keeps its ancestors' slug -- Places|東京
	// is places -- which is the slug the tag Places itself holds, so the two
	// would share one listing. tag_slugs is the way out.
	nested := []Photo{{Published: true, Tags: []Tag{
		{Slug: slugify("Places"), Path: []string{"Places"}, Leaf: "Places"},
		{Slug: slugify("Places-東京"), Path: []string{"Places", "東京"}, Leaf: "東京"},
	}}}
	message = catchFail(t, func() { applyTagSlugs(nested, nil) })
	if !strings.Contains(message, "Places|東京") || !strings.Contains(message, "places") {
		t.Errorf("failed with %q, want the two tags sharing places refused", message)
	}
	if message := catchFail(t, func() {
		applyTagSlugs(nested, map[string]string{"Places|東京": "places-tokyo"})
	}); message != "" {
		t.Errorf("a declared slug did not settle the clash: %s", message)
	}

	// A declared slug that collides with another tag's is still refused.
	message = catchFail(t, func() {
		applyTagSlugs([]Photo{photo()}, map[string]string{"東京": "harbour"})
	})
	if !strings.Contains(message, "harbour") {
		t.Errorf("failed with %q, want the clash refused", message)
	}
}

func TestNamesNobodyPublishesLeaveTheIndex(t *testing.T) {
	// R-20: a name with no address on unpublished photographs only gets no
	// page and no index entry -- the schema holds every slug in the index to
	// ^[a-z0-9-]+$, so carrying "" would make a build that passes produce an
	// index that does not validate.
	library := t.TempDir()

	// Two such places used to collide on the empty slug: "location slug '' is
	// claimed by both Москва and 東京", though neither gets a page.
	photos := []Photo{
		{Published: false, locationPaths: [][]string{{"東京"}}},
		{Published: false, locationPaths: [][]string{{"Москва"}}},
		{Published: true, locationPaths: [][]string{{"Norway"}}},
	}
	var locations []Location
	if message := catchFail(t, func() { locations = loadLocations(library, photos) }); message != "" {
		t.Fatalf("unpublished places failed the build: %s", message)
	}
	if len(locations) != 1 || locations[0].Slug != "norway" {
		t.Errorf("locations are %v, want norway alone", locations)
	}
	if len(photos[0].Locations) != 0 || len(photos[2].Locations) != 1 {
		t.Errorf("photo locations are %v and %v, want none and [norway]",
			photos[0].Locations, photos[2].Locations)
	}

	// The same for an album nobody publishes...
	hidden := []Photo{{ID: "a1", Published: false, albumTags: []string{"東京"}, Albums: []string{""}}}
	var albums []Album
	if message := catchFail(t, func() { albums = loadAlbums(library, hidden) }); message != "" {
		t.Fatalf("an unpublished album failed the build: %s", message)
	}
	if len(albums) != 0 || len(hidden[0].Albums) != 0 {
		t.Errorf("albums are %v with photo albums %v, want neither", albums, hidden[0].Albums)
	}

	// ...and for a tag on an unpublished photograph, while its real tags stay.
	tagged := []Photo{{Published: false, Tags: []Tag{
		{Slug: "", Path: []string{"東京", "夜"}, Leaf: "夜"},
		{Slug: "places-harbour", Path: []string{"Places", "Harbour"}, Leaf: "Harbour"},
	}}}
	if message := catchFail(t, func() { applyTagSlugs(tagged, nil) }); message != "" {
		t.Fatalf("an unpublished tag failed the build: %s", message)
	}
	if len(tagged[0].Tags) != 1 || tagged[0].Tags[0].Slug != "places-harbour" {
		t.Errorf("tags are %v, want places-harbour alone", tagged[0].Tags)
	}
}

func TestADescribedNameMustHaveAnAddress(t *testing.T) {
	// Someone wrote a file for it, so leaving it out silently is not an
	// option, and the failure names the fix rather than asking for a file
	// called ".yaml".
	library := t.TempDir()
	albums := filepath.Join(library, libraryData, "albums")
	if err := os.MkdirAll(albums, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(albums, "tokyo.yaml"), "tag: \"Album|東京\"\n")
	message := catchFail(t, func() {
		loadAlbums(library, []Photo{{ID: "a1", Published: false, albumTags: []string{"東京"}}})
	})
	if !strings.Contains(message, "tokyo.yaml") || !strings.Contains(message, "'slug:'") {
		t.Errorf("failed with %q, want the file and 'slug:' named", message)
	}

	locations := filepath.Join(library, libraryData, "locations")
	if err := os.MkdirAll(locations, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(locations, "tokyo.yaml"), "tag: \"Location|東京\"\n")
	message = catchFail(t, func() {
		loadLocations(library, []Photo{{Published: false, locationPaths: [][]string{{"東京"}}}})
	})
	if !strings.Contains(message, "tokyo.yaml") || !strings.Contains(message, "'slug:'") {
		t.Errorf("failed with %q, want the file and 'slug:' named", message)
	}
}

func TestARejectedSlugSuggestsOnlyWhatExists(t *testing.T) {
	// slugify("東京") is "", and `as in ""` helps nobody.
	message := catchFail(t, func() { slugFor("album", "東京", "東京", "albums/tokyo.yaml") })
	if strings.Contains(message, `as in`) {
		t.Errorf("failed with %q, want no suggestion when nothing can be suggested", message)
	}
	message = catchFail(t, func() { slugFor("album", "東京", "Tokyo", "albums/tokyo.yaml") })
	if !strings.Contains(message, `as in "tokyo"`) {
		t.Errorf("failed with %q, want it to suggest tokyo", message)
	}
}

func TestAltTextIsNeverEmpty(t *testing.T) {
	// D-9: the caption, else the title, else the id -- and a caption or title
	// that says nothing falls through rather than leaving alt="" behind.
	str := func(s string) *string { return &s }
	cases := []struct {
		name           string
		caption, title *string
		want           string
	}{
		{"caption", str("A *quiet* harbour"), str("Harbour"), "A quiet harbour"},
		{"title", nil, str("Harbour"), "Harbour"},
		{"id", nil, nil, "a1b2c3d4e5f60718"},
		{"markup-only caption", str("<br>"), str("Harbour"), "Harbour"},
		{"blank caption", str("   "), str(" Harbour "), "Harbour"},
		{"blank everything", str("   "), str("   "), "a1b2c3d4e5f60718"},
	}
	for _, c := range cases {
		if got := altText(c.caption, c.title, "a1b2c3d4e5f60718"); got != c.want {
			t.Errorf("%s: alt = %q, want %q", c.name, got, c.want)
		}
	}
}

// describe writes one file under _data/<kind>/ and returns the library.
func describe(t *testing.T, library, kind, name, content string) {
	t.Helper()
	dir := filepath.Join(library, libraryData, kind)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, name), content)
}

func TestAlbumAndPlaceFilesAreReadStrictly(t *testing.T) {
	// A misspelt key used to be dropped: "unlsited: true" published the album
	// in every index it meant to stay out of.
	harbour := []Photo{publishedWithAlbums("a1", "Harbour")}
	cases := []struct{ name, file, want string }{
		{"misspelt key", "tag: Album|Harbour\nunlsited: true\n", "unlsited"},
		{"another namespace", "tag: Location|Harbour\n", "Album|<name>"},
		{"no name", "tag: \"Album|\"\n", "Album|<name>"},
		{"two documents", "tag: Album|Harbour\n---\nunlisted: true\n", "more than one YAML document"},
	}
	for _, c := range cases {
		library := t.TempDir()
		describe(t, library, "albums", "harbour.yaml", c.file)
		message := catchFail(t, func() { loadAlbums(library, harbour) })
		if !strings.Contains(message, "harbour.yaml") || !strings.Contains(message, c.want) {
			t.Errorf("%s: failed with %q, want the file and %q named", c.name, message, c.want)
		}
	}

	bergen := []Photo{{ID: "a1", Published: true, locationPaths: [][]string{{"Norway", "Bergen"}}}}
	library := t.TempDir()
	describe(t, library, "locations", "norway-bergen.yaml", "tag: Location|Norway|Bergen\nlatt: 60.39\n")
	message := catchFail(t, func() { loadLocations(library, bergen) })
	if !strings.Contains(message, "norway-bergen.yaml") || !strings.Contains(message, "latt") {
		t.Errorf("failed with %q, want the file and the misspelt key named", message)
	}
}

func TestADescribedTagIsReadAsASidecarsIs(t *testing.T) {
	// A sidecar's tag is trimmed segment by segment, so the file's must be,
	// or "Album| Harbour" describes an album no photograph is in.
	library := t.TempDir()
	describe(t, library, "albums", "harbour.yaml", "tag: \"Album| Harbour \"\ntitle: The harbour\n")
	var albums []Album
	if message := catchFail(t, func() {
		albums = loadAlbums(library, []Photo{publishedWithAlbums("a1", "Harbour")})
	}); message != "" {
		t.Fatalf("failed with %q", message)
	}
	if len(albums) != 1 || albums[0].Title != "The harbour" {
		t.Errorf("albums = %+v, want Harbour titled from its file", albums)
	}
}

func TestTwoFilesDescribingOneNameFailTheBuild(t *testing.T) {
	// The second file used to replace the first without a word.
	library := t.TempDir()
	describe(t, library, "albums", "harbour.yaml", "tag: Album|Harbour\n")
	describe(t, library, "albums", "harbour-again.yaml", "tag: Album|Harbour\nunlisted: true\n")
	message := catchFail(t, func() { loadAlbums(library, []Photo{publishedWithAlbums("a1", "Harbour")}) })
	if !strings.Contains(message, "harbour.yaml") || !strings.Contains(message, "harbour-again.yaml") {
		t.Errorf("failed with %q, want both files named", message)
	}

	library = t.TempDir()
	describe(t, library, "locations", "norway-bergen.yaml", "tag: Location|Norway|Bergen\n")
	describe(t, library, "locations", "bergen.yaml", "tag: Location|Norway|Bergen\n")
	message = catchFail(t, func() {
		loadLocations(library, []Photo{{ID: "a1", Published: true, locationPaths: [][]string{{"Norway", "Bergen"}}}})
	})
	if !strings.Contains(message, "norway-bergen.yaml") || !strings.Contains(message, "bergen.yaml and") {
		t.Errorf("failed with %q, want both files named", message)
	}
}

func TestConfigurationIsOneDocument(t *testing.T) {
	path := filepath.Join(t.TempDir(), "exposer.yaml")
	write(t, path, "title: A Library\n---\nbase_url: https://example.org/\n")
	message := catchFail(t, func() { loadConfig(path) })
	if !strings.Contains(message, "more than one YAML document") {
		t.Errorf("failed with %q, want the second document named", message)
	}
}

func TestAPlacesCoordinatesAreAPairOnTheMap(t *testing.T) {
	bergen := []Photo{{ID: "a1", Published: true, locationPaths: [][]string{{"Norway", "Bergen"}}}}
	cases := []struct{ name, coordinates, want string }{
		{"latitude alone", "lat: 60.39\n", "both 'lat' and 'lon'"},
		{"longitude alone", "lon: 5.32\n", "both 'lat' and 'lon'"},
		{"latitude past the pole", "lat: 95\nlon: 5.32\n", "between -90 and 90"},
		{"longitude past the antimeridian", "lat: 60.39\nlon: 185\n", "between -180 and 180"},
		{"not a number", "lat: .nan\nlon: 5.32\n", "between -90 and 90"},
	}
	for _, c := range cases {
		library := t.TempDir()
		describe(t, library, "locations", "norway-bergen.yaml", "tag: Location|Norway|Bergen\n"+c.coordinates)
		message := catchFail(t, func() { loadLocations(library, bergen) })
		if !strings.Contains(message, "norway-bergen.yaml") || !strings.Contains(message, c.want) {
			t.Errorf("%s: failed with %q, want the file and %q", c.name, message, c.want)
		}
	}

	library := t.TempDir()
	describe(t, library, "locations", "norway-bergen.yaml", "tag: Location|Norway|Bergen\nlat: -90\nlon: 180\n")
	if message := catchFail(t, func() { loadLocations(library, bergen) }); message != "" {
		t.Errorf("coordinates at the edge of their range failed with %q", message)
	}
}

func TestADescribedAlbumNobodyPublishesStillClaimsItsSlug(t *testing.T) {
	// R-20: every name someone described in a file gets its address checked,
	// published or not. Album|東京 declaring "tokyo" and a published
	// Album|Tokyo both entered the index as "tokyo".
	library := t.TempDir()
	describe(t, library, "albums", "tokyo.yaml", "tag: \"Album|東京\"\nslug: tokyo\n")
	photos := []Photo{
		{ID: "a1", Published: false, albumTags: []string{"東京"}},
		publishedWithAlbums("a2", "Tokyo"),
	}
	message := catchFail(t, func() { loadAlbums(library, photos) })
	if !strings.Contains(message, "tokyo") || !strings.Contains(message, "Tokyo") {
		t.Errorf("failed with %q, want the clash on tokyo named", message)
	}
}

func TestADuplicateCopyStillNamesItsPhotograph(t *testing.T) {
	// The library holds both copies; dedupeOriginals keeps one. A featured
	// list or a cover naming the other used to fail as "not a photo in the
	// library".
	taken := "2024-03-04T07:12:00"
	photo := func(source string) Photo {
		return Photo{
			ID: "abc123abc123abc1", Source: source, Published: true, Rating: 4, CapturedAt: &taken,
			File: FileInfo{SHA256: "abc123"}, albumTags: []string{"Street"},
		}
	}
	kept, _ := dedupeOriginals([]Photo{photo("inbox/copy-of-lamp.jpg"), photo("2023/11/street-lamp.jpg")})

	library := t.TempDir()
	describe(t, library, ".", featuredFile, "- inbox/copy-of-lamp.jpg\n- 2023/11/street-lamp.jpg\n")
	var featured []string
	if message := catchFail(t, func() { featured = loadFeatured(library, kept) }); message != "" {
		t.Fatalf("featuring the copy failed with %q", message)
	}
	if len(featured) != 1 || featured[0] != "abc123abc123abc1" {
		t.Errorf("featured = %v, want the one photograph once", featured)
	}

	describe(t, library, "albums", "street.yaml", "tag: Album|Street\ncover: copy-of-lamp.jpg\n")
	var albums []Album
	if message := catchFail(t, func() { albums = loadAlbums(library, kept) }); message != "" {
		t.Fatalf("a cover naming the copy failed with %q", message)
	}
	if len(albums) != 1 || albums[0].Cover == nil || *albums[0].Cover != "abc123abc123abc1" {
		t.Errorf("albums = %+v, want the photograph as cover", albums)
	}
}

func TestATagUnderGearIsNeverCurated(t *testing.T) {
	// R-8 asks whether a photograph was curated into a listing. A sidecar's
	// own Gear|Tripod is gear to every later stage, so it is gear here too;
	// a category merely starting with the word is not.
	display := [][]string{{"Gear", "Tripod"}, {"Gear", "Lens", "Some 40mm"}}
	if got := curatedCount(display); got != 0 {
		t.Errorf("curatedCount = %d for gear alone, want 0", got)
	}
	display = append(display, []string{"Gear Review", "Tripod"})
	if got := curatedCount(display); got != 1 {
		t.Errorf("curatedCount = %d, want Gear Review counted", got)
	}
}

func TestARatingIsWholeFromRejectedToFive(t *testing.T) {
	// R-5: darktable writes -1 for a rejected photograph, and the index keeps
	// it apart from an unrated 0.
	for value, want := range map[any]int{nil: 0, "-1": -1, "0": 0, "4": 4, json.Number("5"): 5} {
		var got int
		if message := catchFail(t, func() { got = ratingOf("x.jpg", value) }); message != "" || got != want {
			t.Errorf("rating %v: got %d, fail() said %q; want %d", value, got, message, want)
		}
	}
	for _, value := range []any{"-2", "6", "2.5"} {
		message := catchFail(t, func() { ratingOf("x.jpg", value) })
		if !strings.Contains(message, "x.jpg") || !strings.Contains(message, "-1 (rejected) to 5") {
			t.Errorf("rating %v: fail() said %q, want the photograph and the range", value, message)
		}
	}
}

func TestTheSchemaAcceptsARejectedPhotograph(t *testing.T) {
	data, err := os.ReadFile(filepath.Join(goldenDir, "index.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	doc["photos"].([]any)[0].(map[string]any)["rating"] = -1
	path := filepath.Join(t.TempDir(), "index.json")
	data, _ = json.Marshal(doc)
	write(t, path, string(data))
	if message := catchFail(t, func() {
		captured(t, quiet, func() { runValidate([]string{"--document", path}) })
	}); message != "" {
		t.Errorf("a rating of -1 failed the schema: %s", message)
	}
}

func TestAPlacesFileIsNamedForItsSlug(t *testing.T) {
	// R-10, as R-3 for an album: Location|Norway|Bergen is norway-bergen.
	bergen := []Photo{{ID: "a1", Published: true, locationPaths: [][]string{{"Norway", "Bergen"}}}}
	library := t.TempDir()
	describe(t, library, "locations", "bergen.yaml", "tag: Location|Norway|Bergen\n")
	message := catchFail(t, func() { loadLocations(library, bergen) })
	if !strings.Contains(message, "bergen.yaml") || !strings.Contains(message, "norway-bergen.yaml") {
		t.Errorf("failed with %q, want the file and the name it should have", message)
	}

	// A declared slug names the file instead.
	library = t.TempDir()
	describe(t, library, "locations", "bergen.yaml", "tag: Location|Norway|Bergen\nslug: bergen\n")
	if message := catchFail(t, func() { loadLocations(library, bergen) }); message != "" {
		t.Errorf("a file named for its declared slug failed with %q", message)
	}
}
