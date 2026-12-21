package main

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type derivative struct {
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Format string `json:"format"`
	Cache  string `json:"cache"`  // relative to the cache root, never deployed
	Public string `json:"public"` // path inside the site tree
	Bytes  int64  `json:"bytes"`
	// A square derivative is centre-cropped, so it does not belong in the
	// srcset of the photograph itself — only where a uniform tile is wanted.
	Square bool `json:"square"`
}

type derivativeManifest struct {
	ParamHash string                  `json:"param_hash"`
	Tooling   map[string]string       `json:"tooling"`
	Photos    map[string][]derivative `json:"photos"`
	// D-7: the average colour, painted under each image so the page never
	// reflows while photos decode. One hex string, no extra request.
	Tones map[string]string `json:"tones"`
}

var formatExt = map[string]string{"jpeg": "jpg", "avif": "avif"}

func toolVersion(name string, args ...string) string {
	out, err := exec.Command(name, args...).Output()
	if err != nil {
		fail("%s is required but did not run: %v", name, err)
	}
	return strings.TrimSpace(strings.SplitN(string(out), "\n", 2)[0])
}

// shortVersion keeps the version out of a tool's banner, for a verbose line:
// "Version: ImageMagick 7.1.2-18 Q16 x86_64 …" becomes "7.1.2-18".
func shortVersion(banner string) string {
	for _, field := range strings.Fields(banner) {
		if field != "" && field[0] >= '0' && field[0] <= '9' {
			return field
		}
	}
	return banner
}

// paramHash makes the cache self-invalidating. Tool versions belong in it:
// without them a darktable or ImageMagick upgrade silently serves derivatives
// rendered by the old toolchain (F-2, F-3).
func paramHash(cfg config, tooling map[string]string) string {
	h := sha256.New()
	fmt.Fprintf(h, "render=%d widths=%v squares=%v formats=%v jq=%d aq=%d", renderVersion,
		cfg.Derivatives.Widths, cfg.Derivatives.SquareWidths, cfg.Derivatives.Formats,
		cfg.Derivatives.JPEGQuality, cfg.Derivatives.AVIFQuality)
	for _, key := range sortedKeys(tooling) {
		fmt.Fprintf(h, " %s=%s", key, tooling[key])
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func loadDocument(path string) Document {
	data, err := os.ReadFile(path)
	if err != nil {
		fail("cannot read index %s: %v (run `make index` first)", path, err)
	}
	var doc Document
	if err := json.Unmarshal(data, &doc); err != nil {
		fail("cannot parse %s: %v", path, err)
	}
	return doc
}

func isRaw(source string) bool {
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(source)), ".")
	return ext != "jpg" && ext != "jpeg"
}

func largest(values []int) int {
	out := 0
	for _, v := range values {
		out = max(out, v)
	}
	return out
}

// ladder returns the long-edge sizes worth rendering: never upscale, and skip a
// size that would duplicate the native one.
func ladder(widths []int, longEdge int) []int {
	var sizes []int
	for _, w := range widths {
		if w <= longEdge {
			sizes = append(sizes, w)
		}
	}
	if len(sizes) == 0 && longEdge > 0 {
		sizes = []int{longEdge}
	}
	return sizes
}

func runDerive(args []string) {
	fs := flag.NewFlagSet("derive", flag.ExitOnError)
	indexPath := fs.String("index", filepath.Join("target", "index.json"), "index to read")
	library := fs.String("library", "source", "library root (read-only)")
	cacheRoot := fs.String("cache", filepath.Join("target", "cache", "derivatives"), "derivative cache root")
	manifestPath := fs.String("manifest", filepath.Join("target", "derivatives.json"), "manifest output")
	configPath := fs.String("config", "", "generator config (default: <library>/_data/exposer.yaml)")
	jobs := fs.Int("jobs", max(1, runtime.NumCPU()/2), "photos rendered concurrently")
	v, q := addOutputFlags(fs)
	fs.Parse(args)
	applyOutputFlags(v, q)
	// One slot per job: with none, every photograph waits for a slot nobody
	// hands out, and Go reports the deadlock rather than exposer the cause.
	if *jobs < 1 {
		fail("--jobs must be at least 1, not %d", *jobs)
	}

	cfg := configFor(*library, *configPath)
	doc := loadDocument(*indexPath)

	var published []Photo
	needsDarktable := false
	for _, photo := range doc.Photos {
		if photo.Published {
			published = append(published, photo)
			needsDarktable = needsDarktable || isRaw(photo.Source)
		}
	}

	tooling := map[string]string{
		"imagemagick": toolVersion("magick", "--version"),
		"exiftool":    toolVersion("exiftool", "-ver"),
	}
	// F-4: darktable develops RAW originals and nothing else, so a library of
	// JPEGs builds without it. Its version is asked for only when a RAW is
	// published, and it keys only the RAWs' renders (renderKeyFor): in the
	// shared hash, adding one RAW to a library or upgrading darktable
	// re-rendered every JPEG it never touched.
	hash := paramHash(cfg, tooling)
	darktable := ""
	if needsDarktable {
		darktable = toolVersion("darktable-cli", "--version")
		tooling["darktable"] = darktable
	}
	for _, tool := range sortedKeys(tooling) {
		detail("%s %s", tool, shortVersion(tooling[tool]))
	}

	scratch, err := os.MkdirTemp("", "exposer-derive-")
	if err != nil {
		fail("cannot create scratch dir: %v", err)
	}
	defer os.RemoveAll(scratch)

	var (
		mu       sync.Mutex
		results  = map[string][]derivative{}
		tones    = map[string]string{}
		rendered int
		reused   int
		failures []string
		outcomes []string // verbose: one line per photo, printed in order once all are done
	)

	started := time.Now()
	sem := make(chan int, *jobs)
	var wg sync.WaitGroup

	for i := range published {
		wg.Add(1)
		go func(photo Photo) {
			defer wg.Done()
			slot := <-sem
			defer func() { sem <- slot }()

			derivs, tone, fresh, err := derivePhoto(photo, *library, *cacheRoot, hash, darktable, cfg,
				filepath.Join(scratch, fmt.Sprintf("w%d", slot)))
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				failures = append(failures, fmt.Sprintf("  %s: %v", photo.Source, err))
				return
			}
			results[photo.ID] = derivs
			tones[photo.ID] = tone
			if fresh {
				rendered++
				outcomes = append(outcomes, photo.Source+"  rendered")
			} else {
				// Not listed: on a warm build that is every photograph, and the
				// line worth reading -- "did my edit arrive?" -- is the rendered one.
				reused++
			}
		}(published[i])
	}
	for slot := 0; slot < *jobs; slot++ {
		sem <- slot
	}
	wg.Wait()
	sort.Strings(outcomes)
	for _, line := range outcomes {
		detail("%s", line)
	}

	if len(failures) > 0 {
		sort.Strings(failures)
		fail("%d photo(s) failed to render:\n%s", len(failures), strings.Join(failures, "\n"))
	}

	manifest := derivativeManifest{ParamHash: hash, Tooling: tooling, Photos: results, Tones: tones}
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		fail("cannot encode manifest: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(*manifestPath), 0o755); err != nil {
		fail("cannot create manifest directory: %v", err)
	}
	if err := os.WriteFile(*manifestPath, append(data, '\n'), 0o644); err != nil {
		fail("cannot write %s: %v", *manifestPath, err)
	}

	count := 0
	for _, derivs := range results {
		count += len(derivs)
	}
	report("%d photos (%d rendered, %d cached), %d derivatives in %s -> %s",
		len(published), rendered, reused, count,
		time.Since(started).Round(time.Millisecond), shown(*manifestPath))
}

// derivePhoto renders one photo's ladder, or reports the cached one untouched.
func derivePhoto(photo Photo, library, cacheRoot, hash, darktable string, cfg config, scratch string) ([]derivative, string, bool, error) {
	if photo.File.Width == nil || photo.File.Height == nil {
		return nil, "", false, fmt.Errorf("no dimensions in the index")
	}
	longEdge := max(*photo.File.Width, *photo.File.Height)
	sizes := ladder(cfg.Derivatives.Widths, longEdge)
	// A square crop is bounded by the short edge, not the long one: cropping to
	// 400 from a 600x300 photograph would have to upscale.
	shortEdge := min(*photo.File.Width, *photo.File.Height)
	squares := ladder(cfg.Derivatives.SquareWidths, shortEdge)

	source := filepath.Join(library, photo.Source)
	renderKey, err := renderKeyFor(photo, source, hash, darktable)
	if err != nil {
		return nil, "", false, err
	}
	dir := filepath.Join(cacheRoot, photo.ID[:2], photo.ID, renderKey)

	wanted := make([]derivative, 0, (len(sizes)+len(squares))*len(cfg.Derivatives.Formats))
	complete := true
	for _, format := range cfg.Derivatives.Formats {
		ext, ok := formatExt[format]
		if !ok {
			return nil, "", false, fmt.Errorf("unknown format %q", format)
		}
		add := func(size int, square bool) {
			name := fmt.Sprintf("%d.%s", size, ext)
			if square {
				name = fmt.Sprintf("%dsq.%s", size, ext)
			}
			d := derivative{
				Width:  size,
				Format: format,
				Cache:  filepath.Join(photo.ID[:2], photo.ID, renderKey, name),
				Square: square,
			}
			if info, err := os.Stat(filepath.Join(dir, name)); err == nil && info.Size() > 0 {
				d.Bytes = info.Size()
			} else {
				complete = false
			}
			wanted = append(wanted, d)
		}
		for _, size := range sizes {
			add(size, false)
		}
		for _, size := range squares {
			add(size, true)
		}
	}

	metaPath := filepath.Join(dir, "meta.json")
	var meta struct {
		Dims   map[string][2]int `json:"dims"`
		Tone   string            `json:"tone"`
		Hashes map[string]string `json:"hashes"`
	}
	if complete {
		if data, err := os.ReadFile(metaPath); err == nil &&
			json.Unmarshal(data, &meta) == nil && len(meta.Dims) == len(wanted) &&
			meta.Tone != "" {
			for i := range wanted {
				if wh, ok := meta.Dims[filepath.Base(wanted[i].Cache)]; ok {
					wanted[i].Width, wanted[i].Height = wh[0], wh[1]
				}
			}
			// A cache written before B-10 has no hashes; it needs hashing
			// once, not rendering again.
			if len(meta.Hashes) != len(wanted) {
				if meta.Hashes, err = hashDerivatives(dir, wanted); err != nil {
					return nil, "", false, err
				}
				if err := saveMeta(metaPath, meta); err != nil {
					return nil, "", false, err
				}
			}
			namePublic(photo.ID, wanted, meta.Hashes)
			return wanted, meta.Tone, false, nil
		}
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, "", false, err
	}
	if err := os.MkdirAll(scratch, 0o755); err != nil {
		return nil, "", false, err
	}

	profile, err := writeProfile(scratch)
	if err != nil {
		return nil, "", false, err
	}
	base := source
	if isRaw(source) {
		base = filepath.Join(scratch, "base.jpg")
		os.Remove(base)
		bound := rawDevelopBound(longEdge, shortEdge, sizes, squares)
		if err := developRaw(source, base, bound, scratch); err != nil {
			return nil, "", false, err
		}
	}

	dims := map[string][2]int{}
	for i := range wanted {
		name := filepath.Base(wanted[i].Cache)
		out := filepath.Join(dir, name)
		quality := cfg.Derivatives.JPEGQuality
		if wanted[i].Format == "avif" {
			quality = cfg.Derivatives.AVIFQuality
		}
		encoder := encode
		if wanted[i].Square {
			encoder = encodeSquare
		}
		w, h, err := encoder(base, profile, out, wanted[i].Width, quality)
		if err != nil {
			return nil, "", false, fmt.Errorf("encoding %s: %w", name, err)
		}
		info, err := os.Stat(out)
		if err != nil {
			return nil, "", false, err
		}
		wanted[i].Width, wanted[i].Height, wanted[i].Bytes = w, h, info.Size()
		dims[name] = [2]int{w, h}
	}

	tone, err := averageTone(base, profile)
	if err != nil {
		return nil, "", false, err
	}

	if err := stampRights(photo, dir, dims); err != nil {
		return nil, "", false, err
	}
	// Re-stat: exiftool rewrites the files, changing their size.
	for i := range wanted {
		if info, err := os.Stat(filepath.Join(dir, filepath.Base(wanted[i].Cache))); err == nil {
			wanted[i].Bytes = info.Size()
		}
	}

	// Hashed last: exiftool has just rewritten every file.
	hashes, err := hashDerivatives(dir, wanted)
	if err != nil {
		return nil, "", false, err
	}
	meta.Dims, meta.Tone, meta.Hashes = dims, tone, hashes
	if err := saveMeta(metaPath, meta); err != nil {
		return nil, "", false, err
	}
	namePublic(photo.ID, wanted, hashes)
	return wanted, tone, true, nil
}

// renderKeyFor is the part of a derivative's cache path that says what it was
// rendered from, beyond the settings in hash.
//
// The photo id is the hash of the original, which an edit in the sidecar never
// touches. A RAW is developed from its sidecar, so the sidecar is in the key:
// without it, re-editing a RAW would keep serving the previous rendering (F-2).
// A JPEG is not developed, but every derivative carries the creator and rights
// the sidecar names (F-16). Leaving those out of the key kept serving the old
// copyright line after it was corrected, under a name that a host may cache
// forever. A photograph that stamps nothing keeps the plain key.
func renderKeyFor(photo Photo, source, hash, darktable string) (string, error) {
	if isRaw(source) {
		sidecarSum, err := hashFile(source + ".xmp")
		if err != nil {
			return "", fmt.Errorf("hashing sidecar: %w", err)
		}
		sum := sha256.Sum256([]byte(hash + "\x00" + darktable + "\x00" + sidecarSum))
		return hex.EncodeToString(sum[:])[:12], nil
	}
	creator, rights := deref(photo.Rights.Creator), deref(photo.Rights.Rights)
	if creator == "" && rights == "" {
		return hash, nil
	}
	sum := sha256.Sum256([]byte(hash + "\x00" + creator + "\x00" + rights))
	return hex.EncodeToString(sum[:])[:12], nil
}

func saveMeta(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

// hashDerivatives keys each cached file's short content hash by its cache name.
func hashDerivatives(dir string, derivs []derivative) (map[string]string, error) {
	hashes := make(map[string]string, len(derivs))
	for _, d := range derivs {
		name := filepath.Base(d.Cache)
		sum, err := hashFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		hashes[name] = sum[:publicHashLen]
	}
	return hashes, nil
}

// publicHashLen is B-10's 8 hex digits: a collision matters only between two
// renderings of one photograph at one size and format, and assembly refuses one.
const publicHashLen = 8

// namePublic gives each derivative its public path (B-10), which names the bytes
// rather than the photograph, so a host may cache it forever:
// photos/img/<id[:2]>/<id>/<id>-<size>.<hash>.<ext>.
func namePublic(id string, derivs []derivative, hashes map[string]string) {
	for i := range derivs {
		cached := filepath.Base(derivs[i].Cache) // 800.avif, 400sq.jpg
		stem, ext, _ := strings.Cut(cached, ".")
		derivs[i].Public = filepath.Join("photos", "img", id[:2], id,
			fmt.Sprintf("%s-%s.%s.%s", id, stem, hashes[cached], ext))
	}
}

// rawDevelopBound is the long edge darktable develops a RAW to: enough for the
// largest size, and enough that the short edge still covers the largest square
// crop. Bounding by the widths alone left a panorama's short edge below the
// square it was cut to, and the square was upscaled (F-5). Never past the
// original's own long edge.
func rawDevelopBound(longEdge, shortEdge int, sizes, squares []int) int {
	bound := largest(sizes)
	if square := largest(squares); square > 0 && shortEdge > 0 {
		// ceil(square * longEdge / shortEdge)
		bound = max(bound, (square*longEdge+shortEdge-1)/shortEdge)
	}
	return min(bound, longEdge)
}

// developRaw reproduces the darktable edit headlessly (F-4). The core flags keep
// it away from the user's darktable database — the library is read-only (R-1).
func developRaw(source, out string, maxWidth int, scratch string) error {
	config := filepath.Join(scratch, "dt")
	cmd := exec.Command("darktable-cli",
		source, source+".xmp", out,
		"--width", strconv.Itoa(maxWidth), "--height", strconv.Itoa(maxWidth),
		"--hq", "true", "--apply-custom-presets", "false",
		"--core", "--configdir", config, "--cachedir", config, "--library", ":memory:")
	if output, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("darktable-cli: %v: %s", err, lastLine(string(output)))
	}
	if info, err := os.Stat(out); err != nil || info.Size() == 0 {
		return fmt.Errorf("darktable-cli produced no output")
	}
	return nil
}

// srgbProfile is the colour space every derivative is written in. It is the
// sRGB-v4 profile from Compact-ICC-Profiles (Clinton Ingram, CC0-1.0,
// github.com/saucecontrol/Compact-ICC-Profiles), as Debian's
// icc-profiles-free ships it: 480 bytes, with sRGB's exact parametric curve.
//
//go:embed srgb.icc
var srgbProfile []byte

// renderVersion moves every derivative's cache key when what a render does
// changes, not just its settings or tools. 2: originals are turned upright
// and converted to sRGB before they are scaled.
const renderVersion = 2

// writeProfile puts srgbProfile where magick can read it, once per scratch
// directory.
func writeProfile(scratch string) (string, error) {
	path := filepath.Join(scratch, "srgb.icc")
	if _, err := os.Stat(path); err == nil {
		return path, nil
	}
	return path, os.WriteFile(path, srgbProfile, 0o644)
}

// upright reads an original as it is meant to be seen (F-4, F-16). A camera
// saves a portrait unrotated with an EXIF Orientation saying how to turn it;
// -strip removes that tag, so the pixels must be turned first or the photograph
// is published on its side. -strip also removes the colour profile, so the
// pixels are converted into sRGB, which a browser assumes of an untagged image:
// a wide-gamut original, Adobe RGB or Display P3, came out dull. An original
// without a profile is taken to be sRGB already and only tagged, which changes
// no pixel.
func upright(base, profile string) []string {
	return []string{base, "-auto-orient", "-profile", profile}
}

// encode resizes to a long-edge box, never upscaling, and strips every tag (F-16).
func encode(base, profile, out string, size, quality int) (int, int, error) {
	box := fmt.Sprintf("%dx%d>", size, size)
	cmd := exec.Command("magick", append(upright(base, profile), "-resize", box,
		"-quality", strconv.Itoa(quality), "-strip",
		"-write", out, "-format", "%w %h", "info:")...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return 0, 0, fmt.Errorf("magick: %v: %s", err, lastLine(string(output)))
	}
	var w, h int
	if _, err := fmt.Sscanf(strings.TrimSpace(string(output)), "%d %d", &w, &h); err != nil {
		return 0, 0, fmt.Errorf("magick reported %q", strings.TrimSpace(string(output)))
	}
	return w, h, nil
}

// encodeSquare is F-7's 1:1 tile: fill a square box from the centre and crop
// whatever the photograph's own shape leaves over. Never upscales, because the
// caller bounds the size by the short edge.
func encodeSquare(base, profile, out string, size, quality int) (int, int, error) {
	box := fmt.Sprintf("%dx%d", size, size)
	cmd := exec.Command("magick", append(upright(base, profile), "-resize", box+"^",
		"-gravity", "center", "-extent", box,
		"-quality", strconv.Itoa(quality), "-strip",
		"-write", out, "-format", "%w %h", "info:")...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return 0, 0, fmt.Errorf("magick: %v: %s", err, lastLine(string(output)))
	}
	var w, h int
	if _, err := fmt.Sscanf(strings.TrimSpace(string(output)), "%d %d", &w, &h); err != nil {
		return 0, 0, fmt.Errorf("magick reported %q", strings.TrimSpace(string(output)))
	}
	return w, h, nil
}

// averageTone is D-7's flat placeholder: the image reduced to a single pixel.
func averageTone(base, profile string) (string, error) {
	out, err := exec.Command("magick", append(upright(base, profile), "-resize", "1x1!",
		"-format", "%[hex:p{0,0}]", "info:")...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("magick: %v: %s", err, lastLine(string(out)))
	}
	hex := strings.TrimSpace(string(out))
	if len(hex) < 6 {
		return "", fmt.Errorf("magick reported tone %q", hex)
	}
	return "#" + strings.ToLower(hex[:6]), nil
}

// stampRights puts creator and rights back after -strip removed everything (F-16).
// One exiftool call per photo rather than per derivative: spawning dominates.
func stampRights(photo Photo, dir string, dims map[string][2]int) error {
	creator, rights := deref(photo.Rights.Creator), deref(photo.Rights.Rights)
	if creator == "" && rights == "" {
		return nil
	}
	args := []string{"-overwrite_original", "-q", "-m"}
	if creator != "" {
		args = append(args, "-Artist="+creator, "-XMP-dc:Creator="+creator)
	}
	if rights != "" {
		args = append(args, "-Copyright="+rights, "-XMP-dc:Rights="+rights)
	}
	for name := range dims {
		args = append(args, filepath.Join(dir, name))
	}
	sort.Strings(args[len(args)-len(dims):])
	if output, err := exec.Command("exiftool", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("exiftool: %v: %s", err, lastLine(string(output)))
	}
	return nil
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return lines[len(lines)-1]
}
