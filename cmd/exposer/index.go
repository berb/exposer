// Stage 1: read the library, write target/index.json.
//
// Reads originals and their XMP sidecars, never writes to either (R-1).
package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/text/unicode/norm"
	"gopkg.in/yaml.v3"
)

const (
	schemaVersion     = 4
	extractorVersion  = 1
	publishMinRating  = 4
	albumNamespace    = "Album"
	locationNamespace = "Location"
	gearNamespace     = "Gear"
	gearCamera        = "Camera"
	gearLens          = "Lens"
)

var originalExts = []string{"jpg", "jpeg", "orf", "arw", "cr2", "cr3", "dng", "nef", "raf", "rw2"}

// R-7: namespaces that exist for the editing workflow and never reach the site.
var workflowNamespaces = map[string]bool{"darktable": true}

var (
	dateTimeRe = regexp.MustCompile(`^(\d{4})[:-](\d{2})[:-](\d{2})[ T](\d{2}):(\d{2}):(\d{2})`)
	numberRe   = regexp.MustCompile(`[-+]?[\d.]+`)
	nonAlnumRe = regexp.MustCompile(`[^a-z0-9]+`)
	dashesRe   = regexp.MustCompile(`-+`)
)

// pyFloat marshals like Python's json module, which keeps the ".0" on integral
// floats. Without it the two implementations differ on every whole number.
type pyFloat float64

func (f pyFloat) MarshalJSON() ([]byte, error) {
	s := strconv.FormatFloat(float64(f), 'g', -1, 64)
	if !strings.ContainsAny(s, ".eE") {
		s += ".0"
	}
	return []byte(s), nil
}

type Tag struct {
	Slug string   `json:"slug"`
	Path []string `json:"path"`
	Leaf string   `json:"leaf"`
}

type Camera struct {
	Make  *string `json:"make"`
	Model *string `json:"model"`
	Lens  *string `json:"lens"`
}

type Exposure struct {
	F       *pyFloat `json:"f"`
	Shutter *string  `json:"shutter"`
	ISO     *int     `json:"iso"`
	Focal   *pyFloat `json:"focal"`
}

type Rights struct {
	Creator *string `json:"creator"`
	Rights  *string `json:"rights"`
}

type FileInfo struct {
	Bytes  int64   `json:"bytes"`
	Width  *int    `json:"width"`
	Height *int    `json:"height"`
	MIME   *string `json:"mime"`
	SHA256 string  `json:"sha256"`
}

type Photo struct {
	ID         string   `json:"id"`
	Source     string   `json:"source"`
	Published  bool     `json:"published"`
	Rating     int      `json:"rating"`
	Label      *string  `json:"label"`
	CapturedAt *string  `json:"captured_at"`
	Title      *string  `json:"title"`
	Caption    *string  `json:"caption"`
	Alt        string   `json:"alt"`
	Tags       []Tag    `json:"tags"`
	Albums     []string `json:"albums"`
	Locations  []string `json:"locations"`
	Camera     Camera   `json:"camera"`
	Exposure   Exposure `json:"exposure"`
	Rights     Rights   `json:"rights"`
	File       FileInfo `json:"file"`

	albumTags     []string
	locationPaths [][]string
	// aliases are the paths of byte-identical copies dedupeOriginals folded
	// into this photograph. The library still holds them, so R-16 and R-3 may
	// name the photograph by any of them.
	aliases []string
	// R-8 asks whether a photograph was given a way to be found. Gear tags are
	// derived from EXIF, not curated, so they are counted separately.
	curatedTags int
}

type Album struct {
	Slug  string  `json:"slug"`
	Tag   string  `json:"tag"`
	Title string  `json:"title"`
	Date  *string `json:"date"`
	Cover *string `json:"cover"`
	// The years the album's published photographs were taken in, earliest and
	// latest. An album is often shot over more than one year, so a single date
	// would describe only its beginning.
	FirstYear  *string `json:"first_year"`
	LastYear   *string `json:"last_year"`
	Intro      *string `json:"intro"`
	PhotoCount int     `json:"photo_count"`
	// F-18: reachable by URL, kept out of indexes, feeds and the sitemap.
	Unlisted bool `json:"unlisted"`
}

type Location struct {
	Slug        string   `json:"slug"`
	Tag         string   `json:"tag"`
	Title       string   `json:"title"`
	Path        []string `json:"path"`
	Lat         *pyFloat `json:"lat"`
	Lon         *pyFloat `json:"lon"`
	Description *string  `json:"description"`
	PhotoCount  int      `json:"photo_count"`
}

type Tooling struct {
	ExifTool  string `json:"exiftool"`
	Extractor int    `json:"extractor"`
}

type Document struct {
	SchemaVersion int        `json:"schema_version"`
	LibraryRoot   string     `json:"library_root"`
	Tooling       Tooling    `json:"tooling"`
	Photos        []Photo    `json:"photos"`
	Albums        []Album    `json:"albums"`
	Locations     []Location `json:"locations"`
	// R-16: the photographer's own selection, in the order they wrote it.
	Featured []string `json:"featured"`
}

type cacheEntry struct {
	Size   int64   `json:"size"`
	MTime  float64 `json:"mtime"`
	SHA256 string  `json:"sha256"`
}

type albumMeta struct {
	Tag      string `yaml:"tag"`
	Slug     string `yaml:"slug"`
	Title    string `yaml:"title"`
	Date     string `yaml:"date"`
	Cover    string `yaml:"cover"`
	Intro    string `yaml:"intro"`
	Unlisted bool   `yaml:"unlisted"`
}

type locationMeta struct {
	Tag         string   `yaml:"tag"`
	Slug        string   `yaml:"slug"`
	Title       string   `yaml:"title"`
	Lat         *float64 `yaml:"lat"`
	Lon         *float64 `yaml:"lon"`
	Description string   `yaml:"description"`
}

// fail ends the build. It is a variable rather than a function so a test can
// reach the paths that use it: R-8's contract violations, R-12's conflicting
// duplicates, an unknown path in featured_photos.yaml, a gear description that
// names nothing. Those paths exist to stop a bad build, and a test that cannot
// call them leaves the loudest part of this program unexercised. Nothing but a
// test may replace it.
var fail = func(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}

// spelledOut holds the letters a slug spells rather than folds (R-20), as a
// reader of the language would spell them.
//
// Two kinds. A letter NFKD leaves with no ASCII form at all used to vanish:
// "Weißbier" slugged to weibier, "Tromsø" to troms, "Łódź" to odz -- a lost
// letter nobody is told about, and two names that lose different letters can
// end up one address. An umlaut is the other kind: NFKD does fold it, to the
// bare vowel, so "Allgäu" slugged to allgau -- readable, and not what German
// writes when it has only ASCII, which is allgaeu. The umlauts are spelled out
// too, which moves an address that an earlier release published; a library
// keeps the old one by declaring it (R-20).
var spelledOut = map[rune]string{
	'ä': "ae", 'Ä': "ae",
	'ö': "oe", 'Ö': "oe",
	'ü': "ue", 'Ü': "ue",
	'ß': "ss", 'ẞ': "ss",
	'æ': "ae", 'Æ': "ae",
	'œ': "oe", 'Œ': "oe",
	'ø': "oe", 'Ø': "oe",
	'ð': "d", 'Ð': "d",
	'þ': "th", 'Þ': "th",
	'đ': "d", 'Đ': "d",
	'ł': "l", 'Ł': "l",
	'ħ': "h", 'Ħ': "h",
	'ŋ': "ng", 'Ŋ': "ng",
	'ŧ': "t", 'Ŧ': "t",
	'ı': "i", 'ſ': "s", 'ĸ': "k",
}

func slugify(text string) string {
	// Spelling comes before normalising, and over composed text: NFKD would
	// have split "ä" into a and a combining diaeresis, leaving nothing for the
	// table to match, and a sidecar may write either form.
	var spelled strings.Builder
	for _, r := range norm.NFC.String(text) {
		if out, spells := spelledOut[r]; spells {
			spelled.WriteString(out)
			continue
		}
		spelled.WriteRune(r)
	}

	var ascii strings.Builder
	for _, r := range norm.NFKD.String(spelled.String()) {
		if r < 128 { // mirrors Python's .encode("ascii", "ignore")
			ascii.WriteRune(r)
		}
	}
	s := nonAlnumRe.ReplaceAllString(strings.ToLower(ascii.String()), "-")
	return strings.Trim(dashesRe.ReplaceAllString(s, "-"), "-")
}

// slugRe is what a slug declared in the library must look like: the shape
// slugify produces, so that a declared address and a generated one cannot be
// told apart in a URL.
var slugRe = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

// slugFor is the address of one album, tag or place: the slug declared for it
// in the library if there is one, otherwise the slug of its name (R-20). A
// name in a script ASCII cannot carry has no slug of its own, and declaring
// one is how its album or tag gets a page at all.
func slugFor(kind, name, declared, where string) string {
	if declared == "" {
		return slugify(name)
	}
	if !slugRe.MatchString(declared) {
		hint := ""
		if suggestion := slugify(declared); suggestion != "" {
			hint = fmt.Sprintf(", as in %q", suggestion)
		}
		fail("%s: %q is not a slug for %s %q; use lower-case letters, digits and single dashes%s",
			where, declared, kind, name, hint)
	}
	return declared
}

func asStrings(v any) []string {
	switch t := v.(type) {
	case nil:
		return nil
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			if s := toString(item); s != "" {
				out = append(out, s)
			}
		}
		return out
	default:
		if s := toString(v); s != "" {
			return []string{s}
		}
		return nil
	}
}

func toString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case json.Number:
		return t.String()
	case bool:
		return strconv.FormatBool(t)
	default:
		return "" // arrays, objects and nil have no scalar form
	}
}

// altText is D-9's alt text: the caption, else the title, else the photo id.
// Each is skipped when it says nothing -- a caption of spaces, or one that is
// all markup, like "<br>" -- since alt text must never be empty.
func altText(caption, title *string, id string) string {
	if caption != nil {
		if text := markdownText(*caption); text != "" {
			return text
		}
	}
	if title != nil {
		if text := strings.TrimSpace(*title); text != "" {
			return text
		}
	}
	return id
}

// pick returns the first non-empty value, mirroring the Python first().
func pick(sources ...any) *string {
	for _, v := range sources {
		if s := toString(v); s != "" {
			return &s
		}
	}
	return nil
}

func lookup(m map[string]any, key string) any {
	if m == nil {
		return nil
	}
	return m[key]
}

func parseNumber(v any) *float64 {
	s := toString(v)
	if s == "" {
		return nil
	}
	match := numberRe.FindString(strings.ReplaceAll(s, "+", ""))
	if match == "" {
		return nil
	}
	f, err := strconv.ParseFloat(match, 64)
	if err != nil {
		return nil
	}
	return &f
}

// parseDateTime shapes exiftool's date into the index's, and rejects one that
// is not a date at all. A camera that lost its clock writes
// "0000:00:00 00:00:00", which matches the pattern and is no capture date: R-8
// must fail the build over it rather than let a photograph reach Hugo with a
// front matter date Hugo refuses to parse.
func parseDateTime(v *string) *string {
	if v == nil {
		return nil
	}
	m := dateTimeRe.FindStringSubmatch(*v)
	if m == nil {
		return nil
	}
	out := fmt.Sprintf("%s-%s-%sT%s:%s:%s", m[1], m[2], m[3], m[4], m[5], m[6])
	// time.Parse is strict about what a day of a month can be, so 0000-00-00,
	// a thirteenth month and a thirty-second day are all refused here.
	if _, err := time.Parse("2006-01-02T15:04:05", out); err != nil {
		return nil
	}
	return &out
}

func compareSlices(a, b []string) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	return len(a) - len(b)
}

func exifToolVersion() string {
	out, err := exec.Command("exiftool", "-ver").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func fileDigest(path, rel string, cache map[string]cacheEntry) string {
	info, err := os.Stat(path)
	if err != nil {
		fail("cannot stat %s: %v", path, err)
	}
	mtime := float64(info.ModTime().UnixNano()) / 1e9
	if hit, ok := cache[rel]; ok && hit.Size == info.Size() && hit.MTime == mtime {
		return hit.SHA256
	}
	fh, err := os.Open(path)
	if err != nil {
		fail("cannot read %s: %v", path, err)
	}
	defer fh.Close()
	digest := sha256.New()
	if _, err := io.Copy(digest, fh); err != nil {
		fail("cannot hash %s: %v", path, err)
	}
	sum := hex.EncodeToString(digest.Sum(nil))
	cache[rel] = cacheEntry{Size: info.Size(), MTime: mtime, SHA256: sum}
	return sum
}

func classifyTags(hierarchical []string) (albums []string, locations [][]string, display [][]string) {
	seenAlbum := map[string]bool{}
	seenLocation := map[string]bool{}
	seenDisplay := map[string]bool{}

	for _, raw := range hierarchical {
		var parts []string
		for _, part := range strings.Split(raw, "|") {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				parts = append(parts, trimmed)
			}
		}
		if len(parts) == 0 {
			continue
		}
		key := strings.Join(parts, "\x00")
		switch {
		case parts[0] == albumNamespace && len(parts) > 1:
			name := strings.Join(parts[1:], "|")
			if !seenAlbum[name] {
				seenAlbum[name] = true
				albums = append(albums, name)
			}
		case parts[0] == locationNamespace && len(parts) > 1:
			if !seenLocation[key] {
				seenLocation[key] = true
				locations = append(locations, parts[1:])
			}
		case len(parts) == 1 || workflowNamespaces[parts[0]]:
			// Workflow tags (R-7): never displayed.
		default:
			if !seenDisplay[key] {
				seenDisplay[key] = true
				display = append(display, parts)
			}
		}
	}
	sort.Strings(albums)
	sort.Slice(locations, func(i, j int) bool { return compareSlices(locations[i], locations[j]) < 0 })
	sort.Slice(display, func(i, j int) bool { return compareSlices(display[i], display[j]) < 0 })
	return albums, locations, display
}

// buildDimensions: RAW files carry no File:ImageWidth; Composite:ImageSize is
// present for both.
// ratingOf reads R-5's rating: none is 0, darktable's rejected is -1, and
// anything a gate cannot be applied to -- 2.5, 7 -- fails the build naming the
// photograph rather than being truncated into a rating nobody gave it.
func ratingOf(rel string, value any) int {
	r := parseNumber(value)
	if r == nil {
		return 0
	}
	if *r != float64(int(*r)) || *r < -1 || *r > 5 {
		fail("%s: rating %v is not a whole number from -1 (rejected) to 5", rel, toString(value))
	}
	return int(*r)
}

// curatedCount is how many display tags a photographer chose, for R-8. Every
// tag under Gear is left out, whoever wrote it: a sidecar's own Gear|Tripod is
// shown and listed as gear by every later stage, and gear tags are no listing
// §12 criterion 4 accepts, so counting it here passed a photograph the build
// then failed at assembly.
func curatedCount(display [][]string) int {
	count := 0
	for _, path := range display {
		if path[0] != gearNamespace {
			count++
		}
	}
	return count
}

// gearKind is the level between Gear and the equipment itself: a camera body
// and a lens are different kinds of thing, and saying so lets a listing put the
// bodies before the glass without guessing from the name.
type gearKind struct {
	kind  string
	value *string
}

// withGearTags appends Gear|Camera|<model> and Gear|Lens|<model>, keeping the
// display tags deduplicated and sorted so the index stays deterministic (F-3).
func withGearTags(display [][]string, values ...gearKind) [][]string {
	seen := map[string]bool{}
	for _, path := range display {
		seen[strings.Join(path, "\x00")] = true
	}
	for _, value := range values {
		name := strings.TrimSpace(deref(value.value))
		if name == "" {
			continue
		}
		path := []string{gearNamespace, value.kind, name}
		key := strings.Join(path, "\x00")
		if seen[key] {
			continue
		}
		seen[key] = true
		display = append(display, path)
	}
	sort.Slice(display, func(i, j int) bool { return compareSlices(display[i], display[j]) < 0 })
	return display
}

// turnedOnItsSide reports an EXIF Orientation of 5 to 8, which exiftool
// prints as a turn of 90 or 270 degrees. The sensor's width and height are
// then the photograph's height and width, and the index records the
// photograph as it is shown: derive turns it upright (F-4), and so does
// darktable for a RAW.
func turnedOnItsSide(image map[string]any) bool {
	orientation := toString(lookup(image, "EXIF:Orientation"))
	return strings.Contains(orientation, "90") || strings.Contains(orientation, "270")
}

func buildDimensions(image map[string]any) (*int, *int) {
	if size := toString(lookup(image, "Composite:ImageSize")); size != "" {
		parts := strings.FieldsFunc(size, func(r rune) bool { return r == 'x' || r == ' ' })
		if len(parts) == 2 {
			w, errW := strconv.Atoi(parts[0])
			h, errH := strconv.Atoi(parts[1])
			if errW == nil && errH == nil {
				return &w, &h
			}
		}
	}
	width := toInt(parseNumber(pickAny(lookup(image, "File:ImageWidth"),
		lookup(image, "EXIF:ImageWidth"), lookup(image, "EXIF:ExifImageWidth"))))
	height := toInt(parseNumber(pickAny(lookup(image, "File:ImageHeight"),
		lookup(image, "EXIF:ImageHeight"), lookup(image, "EXIF:ExifImageHeight"))))
	return width, height
}

func pickAny(sources ...any) any {
	for _, v := range sources {
		if toString(v) != "" {
			return v
		}
	}
	return nil
}

func buildPhoto(source string, image, sidecar map[string]any, library string,
	cache map[string]cacheEntry, minRating int) Photo {

	rel, err := filepath.Rel(library, source)
	if err != nil {
		fail("cannot relativise %s: %v", source, err)
	}

	rating := ratingOf(rel, lookup(sidecar, "XMP:Rating"))
	albums, locations, display := classifyTags(asStrings(lookup(sidecar, "XMP:HierarchicalSubject")))
	curated := curatedCount(display)
	// R-15: the camera and lens are already in the metadata contract (R-4);
	// tagging them costs nothing and turns "everything shot with this lens"
	// into a page.
	display = withGearTags(display,
		gearKind{gearCamera, pick(lookup(image, "EXIF:Model"))},
		gearKind{gearLens, pick(lookup(image, "EXIF:LensModel"))})

	sum := fileDigest(source, rel, cache)

	tags := make([]Tag, 0, len(display))
	for _, path := range display {
		tags = append(tags, Tag{
			Slug: slugify(strings.Join(path, "-")),
			Path: path,
			Leaf: path[len(path)-1],
		})
	}
	albumSlugs := make([]string, 0, len(albums))
	for _, name := range albums {
		albumSlugs = append(albumSlugs, slugify(name))
	}
	locationSlugs := make([]string, 0, len(locations))
	for _, path := range locations {
		locationSlugs = append(locationSlugs, slugify(strings.Join(path, "-")))
	}

	info, err := os.Stat(source)
	if err != nil {
		fail("cannot stat %s: %v", source, err)
	}

	width, height := buildDimensions(image)
	if turnedOnItsSide(image) && width != nil && height != nil {
		width, height = height, width
	}
	title := pick(lookup(sidecar, "XMP:Title"))
	caption := pick(lookup(sidecar, "XMP:Description"))
	// D-9 wants non-empty alt text; the id is the last resort when the library
	// offers nothing to say about the photo. A caption is Markdown (R-4), and
	// alt text is read aloud, so it carries the words without the syntax.
	alt := altText(caption, title, sum[:16])

	var creator *string
	if list := asStrings(lookup(sidecar, "XMP:Creator")); len(list) > 0 {
		creator = &list[0]
	} else {
		creator = pick(lookup(image, "EXIF:Artist"))
	}

	return Photo{
		ID:        sum[:16],
		Source:    rel,
		Published: rating >= minRating,
		Rating:    rating,
		Label:     pick(lookup(sidecar, "XMP:Label")),
		CapturedAt: parseDateTime(pick(lookup(sidecar, "XMP:DateTimeOriginal"),
			lookup(image, "EXIF:DateTimeOriginal"),
			lookup(sidecar, "XMP:CreateDate"),
			lookup(image, "EXIF:CreateDate"))),
		Title:     title,
		Caption:   caption,
		Alt:       alt,
		Tags:      tags,
		Albums:    albumSlugs,
		Locations: locationSlugs,
		Camera: Camera{
			Make:  pick(lookup(image, "EXIF:Make")),
			Model: pick(lookup(image, "EXIF:Model")),
			Lens:  pick(lookup(image, "EXIF:LensModel")),
		},
		Exposure: Exposure{
			F:       toPyFloat(parseNumber(lookup(image, "EXIF:FNumber"))),
			Shutter: pick(lookup(image, "EXIF:ExposureTime")),
			ISO:     toInt(parseNumber(lookup(image, "EXIF:ISO"))),
			Focal:   toPyFloat(parseNumber(lookup(image, "EXIF:FocalLength"))),
		},
		Rights: Rights{
			Creator: creator,
			Rights: pick(lookup(sidecar, "XMP:Rights"),
				lookup(image, "EXIF:Copyright")),
		},
		File: FileInfo{
			Bytes:  info.Size(),
			Width:  width,
			Height: height,
			MIME:   pick(lookup(image, "File:MIMEType")),
			SHA256: sum,
		},
		albumTags:     albums,
		locationPaths: locations,
		curatedTags:   curated,
	}
}

func toPyFloat(v *float64) *pyFloat {
	if v == nil {
		return nil
	}
	f := pyFloat(*v)
	return &f
}

func toInt(v *float64) *int {
	if v == nil {
		return nil
	}
	i := int(*v)
	return &i
}

// validateContract implements R-8 plus D-9.
func validateContract(photo Photo) []string {
	var problems []string
	if photo.CapturedAt == nil {
		problems = append(problems, "no capture date")
	}
	// Any of the three gives the photo a page beyond the timeline, which is what
	// R-8 and acceptance criterion 4 are actually asking for.
	// Gear tags deliberately do not count: nearly every photograph has a camera,
	// so letting them satisfy this would make the check vacuous. R-8 is asking
	// whether the photograph was curated into something findable.
	if photo.curatedTags == 0 && len(photo.Albums) == 0 && len(photo.Locations) == 0 {
		problems = append(problems, "no tags, album or location")
	}
	return problems
}

// declareSlug says, per kind of thing, where its address can be declared when
// its name cannot produce one (R-20).
var declareSlug = map[string]string{
	"album":    "give it a 'slug:' in its album file",
	"tag":      "give it a slug under 'tag_slugs:' in " + configFileName,
	"location": "give it a 'slug:' in its location file",
}

// checkSlug fails the build on a name that cannot be an address: one with no
// ASCII letter or digit in it, such as "東京", whose slug is empty, so that its
// page would be written over the section's own index; or one whose slug an
// earlier name already holds ("Allgäu" and "Allgau"), so that one page would
// overwrite the other and their photographs would merge. owners remembers
// which name holds which slug; nil checks emptiness alone.
func checkSlug(kind, name, slug string, owners map[string]string) {
	if slug == "" {
		fail("%s %q has no letters or digits a URL can carry, so it has no address of its own; "+
			"%s, or rename it with at least one Latin letter or digit", kind, name, declareSlug[kind])
	}
	if owners == nil {
		return
	}
	if previous, taken := owners[slug]; taken && previous != name {
		fail("%ss %q and %q both have the slug %q, so one page would overwrite the other; rename one of them",
			kind, previous, name, slug)
	}
	owners[slug] = name
}

// applyTagSlugs gives every tag the address the configuration declares for it
// (R-20) and then checks the tags that get a page: those on published
// photographs. Two tags with one slug would share a listing, and a tag with
// none would be written over the tags index.
//
// A declared slug that names no tag in the library fails the build, as an
// unused gear or tag description does (R-17, R-19): a setting that does
// nothing is a typo, and a silent one is worse than a loud one.
func applyTagSlugs(photos []Photo, declared map[string]string) {
	used := map[string]bool{}
	for i := range photos {
		kept := make([]Tag, 0, len(photos[i].Tags))
		for _, tag := range photos[i].Tags {
			name := strings.Join(tag.Path, "|")
			if _, ok := declared[name]; ok {
				used[name] = true
			}
			tag.Slug = slugFor("tag", name, declared[name], configFileName)
			// A tag with no address on an unpublished photograph gets no page
			// and is left out of the index, which the schema holds to real
			// slugs. It stays in the sidecar; publishing the photograph makes
			// the check below ask for an address.
			if tag.Slug == "" && !photos[i].Published {
				continue
			}
			kept = append(kept, tag)
		}
		photos[i].Tags = kept
	}
	var unused []string
	for name := range declared {
		if !used[name] {
			unused = append(unused, name)
		}
	}
	if len(unused) > 0 {
		sort.Strings(unused)
		fail("%s: tag_slugs names no tag the library carries: %s",
			configFileName, strings.Join(unused, ", "))
	}

	owners := map[string]string{}
	for _, photo := range photos {
		if !photo.Published {
			continue
		}
		for _, tag := range photo.Tags {
			checkSlug("tag", strings.Join(tag.Path, "|"), tag.Slug, owners)
		}
	}
}

// libraryData is where the library keeps the files that describe the site
// rather than a photograph: albums (R-3), locations (R-10) and pages (R-13).
// One folder keeps them out of the way of the photographs, which may sit in
// any directory the photographer likes (R-9).
const libraryData = "_data"

// featuredFile is R-16's list: library-relative paths to the photographs the
// photographer wants shown first. A list of paths, or the same list under a
// "photos:" key, whichever the file happens to use.
const featuredFile = "featured_photos.yaml"

// loadFeatured resolves those paths to ids. A path that names nothing, or names
// a photograph the gate holds back (R-5), fails the build: silently dropping a
// photograph the photographer asked for by name is exactly the kind of quiet
// skipping R-8 rules out.
func loadFeatured(library string, photos []Photo) []string {
	path := filepath.Join(library, libraryData, featuredFile)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		fail("cannot read %s: %v", path, err)
	}

	var listed []string
	if err := yaml.Unmarshal(data, &listed); err != nil {
		var wrapped struct {
			Photos []string `yaml:"photos"`
		}
		if err := yaml.Unmarshal(data, &wrapped); err != nil {
			fail("%s: %v", path, err)
		}
		listed = wrapped.Photos
	}

	bySource := make(map[string]*Photo, len(photos))
	for i := range photos {
		bySource[filepath.ToSlash(photos[i].Source)] = &photos[i]
		for _, alias := range photos[i].aliases {
			bySource[filepath.ToSlash(alias)] = &photos[i]
		}
	}

	featured := make([]string, 0, len(listed))
	seen := map[string]bool{}
	for _, entry := range listed {
		rel := filepath.ToSlash(strings.TrimSpace(strings.TrimPrefix(entry, "./")))
		if rel == "" {
			continue
		}
		photo, ok := bySource[rel]
		if !ok {
			fail("%s: '%s' is not a photo in the library", path, entry)
		}
		if !photo.Published {
			fail("%s: '%s' is featured but does not pass the publication gate (rating %d)",
				path, entry, photo.Rating)
		}
		if seen[photo.ID] {
			continue
		}
		seen[photo.ID] = true
		featured = append(featured, photo.ID)
	}
	return featured
}

func readYAMLDir(dir string, into func(path string, data []byte)) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var names []string
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".yaml") {
			names = append(names, entry.Name())
		}
	}
	sort.Strings(names)
	for _, name := range names {
		path := filepath.Join(dir, name)
		data, err := os.ReadFile(path)
		if err != nil {
			fail("cannot read %s: %v", path, err)
		}
		into(path, data)
	}
}

// decodeStrict reads one YAML document into out. A key the struct does not
// know fails the build, as it does in the configuration: "unlsited: true" in an
// album file would otherwise publish in every index the album meant to stay
// out of. So does a second document, whose settings would be dropped unread.
func decodeStrict(path string, data []byte, out any) {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)
	if err := decoder.Decode(out); err != nil && !errors.Is(err, io.EOF) {
		fail("%s: %v", path, err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		fail("%s: holds more than one YAML document; everything after the first '---' would be ignored", path)
	}
}

// declaredTag reads the tag an album or location file describes, normalised as
// a sidecar's tag is -- segments trimmed, empty ones dropped -- so that the file
// and the photographs name the same thing the same way. It returns the
// segments below the namespace.
func declaredTag(path, tag, namespace, shape string) []string {
	var parts []string
	for _, part := range strings.Split(tag, "|") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			parts = append(parts, trimmed)
		}
	}
	if len(parts) < 2 || parts[0] != namespace {
		fail("%s: 'tag' must look like '%s', not %q", path, shape, tag)
	}
	return parts[1:]
}

func loadAlbums(library string, photos []Photo) []Album {
	byTag := map[string][]*Photo{}
	for i := range photos {
		for _, tag := range photos[i].albumTags {
			byTag[tag] = append(byTag[tag], &photos[i])
		}
	}

	declared := map[string]albumMeta{}
	declaredFile := map[string]string{}
	readYAMLDir(filepath.Join(library, libraryData, "albums"), func(path string, data []byte) {
		var meta albumMeta
		decodeStrict(path, data, &meta)
		name := strings.Join(declaredTag(path, meta.Tag, albumNamespace, "Album|<name>"), "|")
		if previous, twice := declaredFile[name]; twice {
			fail("%s and %s both describe %q", previous, path, albumNamespace+"|"+name)
		}
		declared[name] = meta
		declaredFile[name] = path
	})

	var unknown []string
	for name := range declared {
		if _, ok := byTag[name]; !ok {
			unknown = append(unknown, name)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		fail("album file matches no photo: %s", strings.Join(unknown, ", "))
	}

	names := make([]string, 0, len(byTag))
	for name := range byTag {
		names = append(names, name)
	}
	sort.Strings(names)

	albums := make([]Album, 0, len(names))
	slugOwner := map[string]string{}
	slugByName := map[string]string{}
	for _, name := range names {
		meta, hasMeta := declared[name]
		members := byTag[name]
		sort.SliceStable(members, func(i, j int) bool {
			a, b := members[i], members[j]
			ac, bc := deref(a.CapturedAt), deref(b.CapturedAt)
			if ac != bc {
				return ac < bc
			}
			return a.ID < b.ID
		})
		var published []*Photo
		for _, p := range members {
			if p.Published {
				published = append(published, p)
			}
		}

		// R-3 keys an album file by the slug of its tag, and the photographs
		// carry that same slug. Taking the slug from the file name instead let
		// the two disagree -- allg-u.yaml declaring Album|Allgäu, whose photos
		// are slugged allgau -- and the album then had a count, an entry in the
		// index and no page at all, with the build still passing.
		slug := slugFor("album", name, meta.Slug, declaredFile[name])
		if slug == "" {
			// A described album must have an address, published or not --
			// someone wrote a file for it. Without a file, an album nobody
			// publishes gets no page, so it is left out of the index rather
			// than carried with an address the schema refuses.
			if hasMeta {
				fail("%s: %q has no letters or digits a URL can carry; declare its address with 'slug:' in this file",
					declaredFile[name], meta.Tag)
			}
			if len(published) == 0 {
				continue
			}
		}
		// R-20: the names that get a page are those on published photographs
		// and every name someone described in a file.
		if len(published) > 0 || hasMeta {
			checkSlug("album", name, slug, slugOwner)
		}
		if hasMeta {
			if base := filepath.Base(declaredFile[name]); base != slug+".yaml" {
				fail("%s: an album file is named for the album's slug, so %q belongs in %s.yaml",
					declaredFile[name], meta.Tag, slug)
			}
		}

		var cover *string
		if hasMeta && meta.Cover != "" {
			var matches []*Photo
			for _, p := range members {
				if p.namedBy(meta.Cover) {
					matches = append(matches, p)
				}
			}
			if len(matches) != 1 {
				fail("%s: cover '%s' matches %d photos in this album",
					declaredFile[name], meta.Cover, len(matches))
			}
			// The cover is drawn on the album's pages and in its link previews,
			// which only a published photograph has derivatives for.
			if !matches[0].Published {
				fail("%s: cover '%s' is in this album but is not published (rating %d is below the gate)",
					declaredFile[name], meta.Cover, matches[0].Rating)
			}
			// Copy: photos is re-sorted later, which would move this value.
			id := matches[0].ID
			cover = &id
		} else if len(published) > 0 {
			id := published[0].ID
			cover = &id
		}

		// published is sorted by capture time, so the span is its ends — but a
		// photograph may carry no capture date at all, and R-8 only fails the
		// build for a published one, so scan rather than index.
		var firstYear, lastYear *string
		for _, p := range published {
			if p.CapturedAt == nil {
				continue
			}
			year := (*p.CapturedAt)[:4]
			if firstYear == nil || year < *firstYear {
				y := year
				firstYear = &y
			}
			if lastYear == nil || year > *lastYear {
				y := year
				lastYear = &y
			}
		}

		var date *string
		if hasMeta && meta.Date != "" {
			d := meta.Date
			date = &d
		} else if len(published) > 0 && published[0].CapturedAt != nil {
			d := (*published[0].CapturedAt)[:10]
			date = &d
		}

		title := name
		if hasMeta && meta.Title != "" {
			title = meta.Title
		}
		var intro *string
		if trimmed := strings.TrimSpace(meta.Intro); trimmed != "" {
			intro = &trimmed
		}

		slugByName[name] = slug
		albums = append(albums, Album{
			Slug:       slug,
			Tag:        albumNamespace + "|" + name,
			Title:      title,
			Date:       date,
			Cover:      cover,
			FirstYear:  firstYear,
			LastYear:   lastYear,
			Intro:      intro,
			PhotoCount: len(published),
			Unlisted:   hasMeta && meta.Unlisted,
		})
	}

	// A photograph carries the slug of each album it belongs to, and an album
	// may have had its address declared in its file rather than taken from its
	// name (R-20). The two must be the one address, as R-3 says, so the slugs
	// resolved here replace what the sidecar's name slugged to.
	for i := range photos {
		if len(photos[i].albumTags) == 0 {
			continue
		}
		slugs := make([]string, 0, len(photos[i].albumTags))
		for _, name := range photos[i].albumTags {
			// An album left out of the index has no slug to carry.
			if slug, ok := slugByName[name]; ok {
				slugs = append(slugs, slug)
			}
		}
		photos[i].Albums = slugs
	}
	return albums
}

// loadLocations implements R-10: every node of the Location hierarchy.
func loadLocations(library string, photos []Photo) []Location {
	nodes := map[string][]string{}
	for _, photo := range photos {
		for _, path := range photo.locationPaths {
			for depth := 1; depth <= len(path); depth++ {
				node := path[:depth]
				nodes[strings.Join(node, "\x00")] = node
			}
		}
	}

	declared := map[string]locationMeta{}
	declaredFile := map[string]string{}
	readYAMLDir(filepath.Join(library, libraryData, "locations"), func(path string, data []byte) {
		var meta locationMeta
		decodeStrict(path, data, &meta)
		place := declaredTag(path, meta.Tag, locationNamespace, "Location|<place>")
		key := strings.Join(place, "\x00")
		if previous, twice := declaredFile[key]; twice {
			fail("%s and %s both describe %q", previous, path, locationNamespace+"|"+strings.Join(place, "|"))
		}
		checkCoordinates(path, meta.Lat, meta.Lon)
		declared[key] = meta
		declaredFile[key] = path
	})

	var unknown []string
	for key := range declared {
		if _, ok := nodes[key]; !ok {
			unknown = append(unknown, strings.ReplaceAll(key, "\x00", "|"))
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		fail("location file matches no photo: %s", strings.Join(unknown, ", "))
	}

	keys := make([][]string, 0, len(nodes))
	for _, node := range nodes {
		keys = append(keys, node)
	}
	sort.Slice(keys, func(i, j int) bool { return compareSlices(keys[i], keys[j]) < 0 })

	locations := make([]Location, 0, len(keys))
	seenSlugs := map[string]string{}
	slugByKey := map[string]string{}
	for _, node := range keys {
		key := strings.Join(node, "\x00")
		meta := declared[key]

		// A photo tagged Germany|Ulm counts for Germany too (R-6).
		count := 0
		for _, photo := range photos {
			if !photo.Published {
				continue
			}
			for _, path := range photo.locationPaths {
				if len(path) >= len(node) && compareSlices(path[:len(node)], node) == 0 {
					count++
					break
				}
			}
		}

		slug := slugFor("location", strings.Join(node, "|"), meta.Slug, declaredFile[key])
		if slug == "" {
			// A described place must have an address, published or not --
			// someone wrote a file for it. Without one, a place no published
			// photograph carries gets no page, so it is left out of the index
			// rather than carried with an address the schema refuses. It never
			// enters the clash check either: two such places share nothing.
			if file, has := declaredFile[key]; has {
				fail("%s: %q has no letters or digits a URL can carry; declare its address with 'slug:' in this file",
					file, locationNamespace+"|"+strings.Join(node, "|"))
			}
			if count == 0 {
				continue
			}
			checkSlug("location", strings.Join(node, "|"), slug, nil)
		}
		// R-10 names a place's file for its slug, as R-3 names an album's.
		if file, has := declaredFile[key]; has {
			if base := filepath.Base(file); base != slug+".yaml" {
				fail("%s: a place's file is named for its slug, so %q belongs in %s.yaml",
					file, locationNamespace+"|"+strings.Join(node, "|"), slug)
			}
		}
		if previous, clash := seenSlugs[slug]; clash {
			fail("location slug '%s' is claimed by both %s and %s",
				slug, previous, strings.Join(node, "|"))
		}
		seenSlugs[slug] = strings.Join(node, "|")

		// A place no file describes is named by its whole hierarchy, as it has
		// always been written on the site (R-6); the title in its file (R-10)
		// replaces that wherever the place is named (F-8a).
		title := strings.Join(node, hierarchySeparator)
		if meta.Title != "" {
			title = meta.Title
		}
		var description *string
		if trimmed := strings.TrimSpace(meta.Description); trimmed != "" {
			description = &trimmed
		}

		slugByKey[key] = slug
		locations = append(locations, Location{
			Slug:        slug,
			Tag:         locationNamespace + "|" + strings.Join(node, "|"),
			Title:       title,
			Path:        node,
			Lat:         toPyFloat(meta.Lat),
			Lon:         toPyFloat(meta.Lon),
			Description: description,
			PhotoCount:  count,
		})
	}

	// As with an album, a place may have its address declared in its file
	// (R-20), so a photograph's location slugs are the ones resolved here
	// rather than what its tag's name slugged to.
	for i := range photos {
		if len(photos[i].locationPaths) == 0 {
			continue
		}
		slugs := make([]string, 0, len(photos[i].locationPaths))
		for _, path := range photos[i].locationPaths {
			// A place left out of the index has no slug to carry.
			if slug, ok := slugByKey[strings.Join(path, "\x00")]; ok {
				slugs = append(slugs, slug)
			}
		}
		photos[i].Locations = slugs
	}
	return locations
}

// checkCoordinates holds a place's coordinates to what a map can show: both or
// neither, each in its range. Half a pair used to be counted as mapped and
// then dropped by every page, and a latitude of 95 failed only the schema.
func checkCoordinates(path string, lat, lon *float64) {
	if (lat == nil) != (lon == nil) {
		fail("%s: a place's coordinates are a pair; give both 'lat' and 'lon', or neither", path)
	}
	if lat == nil {
		return
	}
	if !(*lat >= -90 && *lat <= 90) {
		fail("%s: 'lat' must be between -90 and 90, not %v", path, *lat)
	}
	if !(*lon >= -180 && *lon <= 180) {
		fail("%s: 'lon' must be between -180 and 180, not %v", path, *lon)
	}
}

// dedupeOriginals collapses byte-identical originals imported more than once.
//
// The id is a content hash (§11 Q7), so two copies of one photograph claim the
// same id and the same URL — they are the same photograph, not a collision. The
// canonical copy is the lexicographically first path, which keeps the index
// deterministic (F-3) regardless of scan order.
//
// Divergent curation is a different matter: same pixels, two different sets of
// ratings or tags is a conflict only darktable can settle, so it fails loudly
// rather than picking a winner (R-8's principle: never skip silently).
func dedupeOriginals(photos []Photo) ([]Photo, int) {
	bySum := map[string][]Photo{}
	var order []string
	for _, photo := range photos {
		if _, seen := bySum[photo.File.SHA256]; !seen {
			order = append(order, photo.File.SHA256)
		}
		bySum[photo.File.SHA256] = append(bySum[photo.File.SHA256], photo)
	}

	var kept []Photo
	var conflicts []string
	collapsed := 0
	for _, sum := range order {
		group := bySum[sum]
		sort.Slice(group, func(i, j int) bool { return group[i].Source < group[j].Source })
		if len(group) == 1 {
			kept = append(kept, group[0])
			continue
		}
		reference := curationFingerprint(group[0])
		for _, other := range group[1:] {
			if curationFingerprint(other) != reference {
				conflicts = append(conflicts, fmt.Sprintf(
					"  %s and %s are the same file but carry different metadata",
					group[0].Source, other.Source))
			}
		}
		for _, other := range group[1:] {
			group[0].aliases = append(group[0].aliases, other.Source)
		}
		kept = append(kept, group[0])
		collapsed += len(group) - 1
		for _, other := range group[1:] {
			detail("%s  same original as %s, which is kept", other.Source, group[0].Source)
		}
	}

	if len(conflicts) > 0 {
		sort.Strings(conflicts)
		fail("%d duplicate original(s) disagree about their metadata:\n%s",
			len(conflicts), strings.Join(conflicts, "\n"))
	}
	return kept, collapsed
}

// namedBy reports whether a file name is this photograph's, under its own path
// or a duplicate's, as an album's cover: names it.
func (p *Photo) namedBy(name string) bool {
	if filepath.Base(p.Source) == name {
		return true
	}
	for _, alias := range p.aliases {
		if filepath.Base(alias) == name {
			return true
		}
	}
	return false
}

func curationFingerprint(photo Photo) string {
	subset := struct {
		Rating                 int
		Label, Captured        *string
		Title, Caption         *string
		Tags                   []Tag
		Albums, Locations      []string
		AlbumTags, LocationSet any
	}{
		photo.Rating, photo.Label, photo.CapturedAt, photo.Title, photo.Caption,
		photo.Tags, photo.Albums, photo.Locations, photo.albumTags, photo.locationPaths,
	}
	data, err := json.Marshal(subset)
	if err != nil {
		fail("cannot fingerprint %s: %v", photo.Source, err)
	}
	return string(data)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func runIndex(args []string) {
	fs := flag.NewFlagSet("index", flag.ExitOnError)
	library := fs.String("library", "source", "library root (read-only)")
	out := fs.String("out", filepath.Join("target", "index.json"), "index output path")
	cachePath := fs.String("cache", filepath.Join("target", "cache", "hashes-go.json"), "hash cache path")
	exifCachePath := fs.String("exif-cache", "", "metadata cache path (default: exif.json beside --cache)")
	configPath := fs.String("config", "", "generator config (default: <library>/_data/exposer.yaml)")
	minRating := fs.Int("min-rating", publishMinRating, "publication gate (default: the config's min_rating)")
	v, q := addOutputFlags(fs)
	fs.Parse(args)
	applyOutputFlags(v, q)

	// R-5's gate lives in the library's configuration, since it describes that
	// library's star discipline rather than this build. The flag still wins,
	// for trying a different gate without editing anything.
	explicitRating := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "min-rating" {
			explicitRating = true
		}
	})
	if !explicitRating {
		*minRating = configFor(*library, *configPath).MinRating
	}

	if info, err := os.Stat(*library); err != nil || !info.IsDir() {
		fail("library not found: %s", *library)
	}

	if *exifCachePath == "" {
		*exifCachePath = filepath.Join(filepath.Dir(*cachePath), "exif.json")
	}
	exifTool := exifToolVersion()
	scanned, _ := scanLibrary(*library, *exifCachePath, exifTool)

	cache := map[string]cacheEntry{}
	if data, err := os.ReadFile(*cachePath); err == nil {
		_ = json.Unmarshal(data, &cache)
	}

	sources := make([]string, 0, len(scanned))
	for source := range scanned {
		if !strings.HasSuffix(strings.ToLower(source), ".xmp") {
			sources = append(sources, source)
		}
	}
	sort.Strings(sources)

	photos := make([]Photo, 0, len(sources))
	type failure struct {
		source   string
		problems []string
	}
	var failures []failure
	unedited := 0

	for _, source := range sources {
		sidecarPath := source + ".xmp"
		sidecar := scanned[sidecarPath]
		photo := buildPhoto(source, scanned[source], sidecar, *library, cache, *minRating)
		photos = append(photos, photo)

		// A sidecar that exists but yields no XMP is corrupt, and would otherwise
		// drop the photo below the gate without a word (R-8: no silent skipping).
		if _, err := os.Stat(sidecarPath); err == nil {
			readable := false
			for key := range sidecar {
				if strings.HasPrefix(key, "XMP:") {
					readable = true
					break
				}
			}
			if !readable {
				reason := "no XMP metadata found"
				if warning := toString(lookup(sidecar, "ExifTool:Warning")); warning != "" {
					reason = warning
				}
				failures = append(failures, failure{photo.Source,
					[]string{fmt.Sprintf("unreadable sidecar (%s)", reason)}})
			}
		} else {
			unedited++
			detail("%s  not published: no sidecar", photo.Source)
		}
		if _, err := os.Stat(sidecarPath); err == nil && !photo.Published {
			detail("%s  not published: rating %d is below %d", photo.Source, photo.Rating, *minRating)
		}

		if photo.Published {
			if problems := validateContract(photo); len(problems) > 0 {
				failures = append(failures, failure{photo.Source, problems})
			}
		}
	}

	if len(failures) > 0 {
		sort.Slice(failures, func(i, j int) bool { return failures[i].source < failures[j].source })
		lines := make([]string, 0, len(failures))
		for _, f := range failures {
			lines = append(lines, fmt.Sprintf("  %s: %s", f.source, strings.Join(f.problems, ", ")))
		}
		fail("%d photo(s) violate the metadata contract:\n%s",
			len(failures), strings.Join(lines, "\n"))
	}

	photos, collapsed := dedupeOriginals(photos)

	byID := map[string]string{}
	for _, photo := range photos {
		if previous, clash := byID[photo.ID]; clash {
			fail("id collision: %s and %s", photo.Source, previous)
		}
		byID[photo.ID] = photo.Source
	}

	applyTagSlugs(photos, configFor(*library, *configPath).TagSlugs)
	albums := loadAlbums(*library, photos)
	locations := loadLocations(*library, photos)

	sort.SliceStable(photos, func(i, j int) bool {
		a, b := photos[i], photos[j]
		if ac, bc := deref(a.CapturedAt), deref(b.CapturedAt); ac != bc {
			return ac < bc
		}
		return a.ID < b.ID
	})

	document := Document{
		SchemaVersion: schemaVersion,
		LibraryRoot:   *library,
		Tooling:       Tooling{ExifTool: exifTool, Extractor: extractorVersion},
		Photos:        photos,
		Albums:        albums,
		Locations:     locations,
		Featured:      loadFeatured(*library, photos),
	}

	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(document); err != nil {
		fail("cannot encode index: %v", err)
	}

	if err := os.MkdirAll(filepath.Dir(*out), 0o755); err != nil {
		fail("cannot create output directory: %v", err)
	}
	if err := os.WriteFile(*out, buf.Bytes(), 0o644); err != nil {
		fail("cannot write %s: %v", *out, err)
	}

	if err := os.MkdirAll(filepath.Dir(*cachePath), 0o755); err != nil {
		fail("cannot create cache directory: %v", err)
	}
	cacheJSON, err := json.MarshalIndent(cache, "", "  ")
	if err != nil {
		fail("cannot encode cache: %v", err)
	}
	if err := os.WriteFile(*cachePath, append(cacheJSON, '\n'), 0o644); err != nil {
		fail("cannot write %s: %v", *cachePath, err)
	}

	published, mapped := 0, 0
	for _, photo := range photos {
		if photo.Published {
			published++
		}
	}
	for _, location := range locations {
		if location.Lat != nil && location.Lon != nil {
			mapped++
		}
	}
	note := ""
	if unedited > 0 {
		note = fmt.Sprintf(", %d without a sidecar", unedited)
	}
	if collapsed > 0 {
		note += fmt.Sprintf(", %d duplicate original(s) collapsed", collapsed)
	}
	report("%d photos (%d published%s), %d albums, %d locations (%d mappable) -> %s",
		len(photos), published, note, len(albums), len(locations), mapped, shown(*out))
}
