# Changelog

All notable changes to exposer, newest first. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Changed

- A photograph rejected in darktable keeps its rating of -1 in `index.json`, and `exposer validate` accepts it; it used to fail validation. A rating that is not a whole number from -1 to 5 now fails the build, naming the photograph.
- The derivative settings in `_data/exposer.yaml` are checked when the configuration is read. `formats` must include `jpeg`: a site without JPEGs used to fail deep inside Hugo. An unknown format, a size listed twice, a size below 1 or an empty `square_widths` also fails, naming the setting; an empty `square_widths` used to render each photograph's whole short side as its tile.
- Front matter of a page under `_data/pages/` may hold only `title`, `menu` and `weight`. Any other key, such as a misspelt `menue: true`, fails the build naming it, instead of quietly leaving the page out of the menu. Descriptions under `_data/gear/` and `_data/tags/` still accept any key.
- A place's file under `_data/locations/` must be named for the place's address, as an album's file already is: `Location|Norway|Bergen` is described in `norway-bergen.yaml`, or in the file named for the `slug:` it declares. A misnamed file used to work and now fails the build, naming the file it should be — rename it to build again.
- An unlisted album is no longer named on its photographs' own pages, and its page and the photo pages inside it tell search engines not to index them. It was already left out of indexes, feeds and the sitemap, but each of its photographs linked to it.
- Photographs are published upright. A camera that saves a portrait unrotated, with a note in its EXIF data saying how to turn it, used to be published on its side; `index.json` now also records such a photograph's width and height as it is shown. Every image is also converted to sRGB, so an original in Adobe RGB or Display P3 no longer looks dull. **Every derivative is rendered again once, so every image address changes and a deploy uploads all images again.**

### Fixed

- The configuration `exposer init` writes now describes addresses as they are made since 0.3.2: "Allgäu" is `allgaeu`, not `allgau`. Its `tag_slugs` example also names a tag that can have a page — a tag of one level, such as `Москва`, never gets one, so a build with the old example copied in failed.
- A portrait photograph smaller than 800 pixels on its long edge is laid out in its own shape. Its square thumbnail could be wider than its largest image, and the page then reserved a square for it.
- An album's intro is Markdown on the album's own page too, as it already was on the album index; the page used to print the asterisks and brackets. Link previews carry its words without the markup.
- A link preview of `/photos/` names the page that address is published as, the front page, rather than `/photos/`.
- The album and tag indexes say "1 album" and "1 tag" rather than "1 albums" and "1 tags".
- A place on the equator, at latitude 0, shows its coordinates on its page; they were left out as if it had none.
- A screen reader can open a photograph full screen. It activates the photograph by clicking the element announced as the button, and that click never reached the code that opens full screen. Beside a tall portrait, the empty part of the column is no longer part of the photograph's focus outline.
- A Hugo of the right version is accepted however it was built. One built by a package manager or from source prints its version without a commit, and was refused as a different version — on macOS, where the Hugo on `PATH` is the only one exposer can use, that left no way to build.
- `exposer derive --jobs 0` says that it needs at least one job, instead of stopping with Go's "all goroutines are asleep"; `--jobs -1` no longer crashes.
- `exposer init` takes `-v` and `-q` like every other command, before or after the library, and `exposer serve -q` no longer prints a line per request.
- A library whose path starts with `#` or `-`, such as `./#archive`, builds; exiftool read nothing from it and the build failed with "cannot parse exiftool output". When exiftool is missing, the error now says so instead of ending at "exiftool failed:".
- A file under `_data/gear/` that names no camera or lens now fails the build even when no published photograph records a camera or lens, as it already did when one did.
- A page or description under `_data/` saved with Windows line endings keeps its front matter, instead of showing it on the page as text between rules. Empty front matter (`---` directly followed by `---`) no longer swallows the page down to its first horizontal rule, and front matter that is not valid YAML now fails the build naming the file, instead of silently dropping the page's title and menu entry.
- A photograph whose caption is only spaces or only markup, such as `<br>`, now takes its alt text from its title, or else its id, instead of having empty alt text.
- Album and place files under `_data/` are now read as strictly as `_data/exposer.yaml`: a key exposer does not know, such as a misspelt `unlsited: true`, fails the build naming it instead of being ignored. So do a `tag:` outside the file's own namespace (`Location|…` in an album file), one with no name after the namespace, two files describing the same album or place, and a file — the configuration too — holding a second YAML document after `---`. A tag written with spaces around its parts, `Album| Harbour`, now describes the album its photographs are in.
- A place's coordinates must now be a pair inside their ranges. A file giving `lat` without `lon`, or the reverse, fails the build, instead of being counted as a mapped place and then shown on no page; so does a latitude outside -90 to 90 or a longitude outside -180 to 180, which used to fail only `exposer validate`.
- An album file whose album has no published photographs now has its address checked like any other: an unpublished `Album|東京` declaring `slug: tokyo` beside a published `Album|Tokyo` fails the build naming both, instead of putting two albums with one address in the index.
- When the library holds the same original twice, `_data/featured_photos.yaml` and an album's `cover:` may name either copy. Naming the copy that was not kept used to fail the build with "is not a photo in the library".
- Publishing a library's first RAW photograph, or upgrading darktable, now re-renders only the RAW photographs instead of every JPEG as well. A library that already publishes RAW photographs re-renders its JPEGs once with this release.
- The square thumbnails of a wide RAW panorama are no longer upscaled: darktable now develops it large enough that its short side covers the largest square.
- A tag counts as camera or lens gear only when its first level is `Gear`, at every stage of the build. A tag of your own starting with the word, such as `Gear Review|Tripod`, now counts as a curated tag, so its photographs no longer fail the build at the end as "only on the timeline". A camera or lens given its own address under `tag_slugs:` no longer counts as a curated listing. A `Gear|…` tag written in a sidecar is gear, not a curated tag: a published photograph with no other tag, album or place now fails at the start of the build, where that check belongs, rather than at the end.

## [0.3.3] - 2026-11-12

### Fixed

- An album, tag or place whose name has no address and that only unpublished photographs carry is now left out of the index, instead of sitting in it with an empty address the index's own schema refuses. Two such names also no longer fail the build with "location slug '' is claimed by both" — neither gets a page, so there is nothing to claim.
- An album or location file describing a name that cannot produce an address now fails saying what to do — declare the address with `slug:` in that file — instead of asking for a file named `.yaml`.
- Declaring a slug that is not one, such as `slug: 東京`, no longer suggests the empty string as the fix.

## [0.3.2] - 2026-10-17

### Added

- An album, a place or a tag can be given the address it is published at: `slug:` in its file under `_data/albums/` or `_data/locations/`, and `tag_slugs:` in `_data/exposer.yaml` for a tag. This is what makes a name in another script publishable — `Album|東京` has no address of its own — and the album's file is then named for the slug it declares.

### Fixed

- An address spells a letter out instead of folding or dropping it: `Allgäu` is now `allgaeu` rather than `allgau`, `Ulmer Münster` is `ulmer-muenster`, `Weißbier` is `weissbier` rather than `weibier`, `Tromsø` is `tromsoe` rather than `troms`, `Łódź` is `lodz` rather than `odz`, `Œuvre` is `oeuvre` rather than `uvre`.

**This moves addresses that earlier releases published.** An album, place or tag whose name carries an umlaut, `ß`, `ø`, `œ`, `æ`, `ł`, `đ` or `þ` is published at a new URL, and the old one stops working. To keep the old address, declare it: `slug: allgau` in the album's or place's file, or under `tag_slugs:` in `_data/exposer.yaml` for a tag. The addresses a library publishes are the `slug` values in `target/index.json`, so a build with the previous version lists exactly what to pin.

## [0.3.1] - 2026-10-17

### Fixed

- A place's `title:` in `_data/locations/` is now used. The location page, its chips and the lists on the front page all ignored it and wrote the hierarchy instead ("Norway » Bergen"). A place without a file, or without a title in it, is still named by its hierarchy.
- An album, tag or place whose name has no letter or digit a URL can carry, such as `Album|東京`, now fails the build naming it. Its page used to be written over the albums or tags index. Two albums or tags that reduce to the same address, such as `Allgäu` and `Allgau`, now fail the build too, where they were silently merged into one page. A name that only appears on unpublished photos is not affected.
- An album file whose `cover:` names a photograph below the publication gate now fails the build, naming the file and the rating. The album used to point at an image the site does not contain.
- Correcting a photograph's creator or copyright in its sidecar now reaches the published images. For a JPEG, the old line stayed stamped into every image until the cache was cleared by hand. Images of photographs that carry a creator or copyright are rendered once more on the next build; their names do not change unless their bytes do.
- A photograph exiftool could not read, such as one still being copied in or without read permission, is now named with the reason, and is read again on the next build. Its failure used to be remembered until the file's size or modification time changed, so fixing the permissions did not help, and the photograph was left out of the index without a word.
- An album file whose name is not the slug of its tag now fails the build, naming the file it should be. `_data/albums/allg-u.yaml` describing `Album|Allgäu` used to leave the album with a photo count in the index and no page on the site, and the build still passed.

## [0.3.0] - 2026-10-10

### Added

- The footer credit names the version that built the site: "Generated by exposer v0.3.0 and Hugo". A binary without a stamped version, such as one built straight from a checkout, credits exposer without one.

### Fixed

- A photograph whose camera recorded `0000:00:00 00:00:00` as its capture time is now reported as having no capture date, naming the file, instead of failing the build several stages later with nothing but an exit status. The same holds for any impossible date, such as a thirteenth month.
- When the site generator fails, its own errors are printed with the failure. A broken page or template used to leave only `hugo failed: exit status 1`.

## [0.2.0] - 2026-09-23

### Changed

- **Images, fonts and the script are named after their contents**, as in `/photos/img/3f/3f9c2a1b7e4d05a7/3f9c2a1b7e4d05a7-800.a41c09e2.avif`, so a host can cache them forever. Different bytes always mean a different name, and the build fails if a name and its contents disagree. Links to the old image addresses stop working and the first deploy uploads every image once; page addresses are unchanged, and an existing derivative cache is hashed rather than rendered again.
- **Builds skip what has not changed.** Metadata is read only for new or edited files, and in parallel. On a library of 353 photographs a build with nothing to render went from 14 seconds to 3, and a first build's metadata from 11 seconds to 3.
- **Captions are Markdown**, so they can carry emphasis and links; raw HTML in one is dropped. Where a caption is used as text — the `alt` a screen reader reads, the description a link unfurls — it carries its words without the markup.
- **A photograph inside a listing pages differently.** Three thumbnails replace two: previous, this photograph and next, filled from the left, with no wrap round the ends. The middle one, "Photo details", leads to the photograph's own page and replaces the "All details" button. The left and right arrow keys step between neighbours, and the neighbouring pages are fetched in advance — the pages only, about 7 KB each, never their photographs.
- **The "Full screen" button is gone from every photo page.** The photograph itself is the control: click it, or reach it with Tab and press Enter or Space.
- **A tag chip reads without its top level** wherever one appears: `Places|Harbour|Dock` reads `Harbour » Dock`. Headings still name a tag in full.
- **The front page and the menu:** the "Albums" and "Years" headings are no longer links, the tag chips gained an "All tags" link like the lists above them, and the menu lists Tags before Gear.
- **The footer's imprint link comes last**, after the credit and a middle dot.

### Fixed

- A thumbnail on the album index, the tags page or the gear page now opens that photograph inside the album, tag or camera it was shown under, with its neighbours, instead of the photograph's own page. The front page still leads to the photograph's own page, standing for no listing, and gear still grants a photograph no way to be reached, since every photograph has a camera.

## [0.1.4] - 2026-09-22

### Added

- `-v`/`--verbose` says why each photograph was not published (below the rating gate, no sidecar, a duplicate), which photographs were rendered rather than taken from the cache, which tools and Hugo were used, and how long each stage took.
- `-q`/`--quiet` prints nothing but errors, for scheduled builds.
- The footer line accepts inline Markdown, so it can carry a link: `footer_line: "© 2026 [Jane Doe](https://example.com)"`.

### Changed

- A build without a configuration says so once instead of three times, and summary lines show paths relative to the current directory.
- Release archives carry their version in the name, as in `exposer_0.1.4_linux_amd64.tar.gz`. `SHA256SUMS` keeps its fixed name, and the README's download commands read the current archive's name from it.
- A photograph's page tells the browser the width it will really be drawn at, including when the window's height limits it, so desktops download a quarter less for the same picture.

## [0.1.3] - 2026-09-21

### Added

- The footer credits the tools that built the site: "Generated by exposer and Hugo", linking to both projects. When an imprint page is set, its link comes first.

### Changed

- **Breaking:** the `footer_note` setting in `exposer.yaml` is now `footer_line`. A configuration still using the old name fails with a message saying so.
- **Breaking:** a setting exposer does not know now fails the build and names it, instead of being silently ignored. A misspelt key no longer leaves the site built on a default.
- Photos gain a 1200 px size, so phones and small laptops download about a third less per photo.
- The fullscreen script is minified: under 1 KB gzipped, now served as `fullscreen.min.js`.
- Messages, help text and the configuration template are written in plain words, without the specification's internal references.

## [0.1.2] - 2026-09-21

### Added

- Ready-to-run binaries for Linux and macOS, on amd64 and arm64, with every release. Installing no longer needs Go. Each archive is listed in `SHA256SUMS` and attested by the workflow that built it. The macOS binaries are not signed by Apple; see the README.

## [0.1.1] - 2026-09-21

This release has no downloadable binaries: its tag predates the release workflow. Install it with `go install`, or use 0.1.2, which is otherwise the same.

### Added

- `exposer init <library>` writes a commented configuration, holding exactly the defaults, to `<library>/_data/exposer.yaml`, and never replaces an existing one.
- `exposer --version` reports the release and the Hugo version it renders with.

### Changed

- The README shows an example of a generated site, and warns that Ubuntu 24.04 LTS ships only ImageMagick 6, which has no `magick` command.

## [0.1.0] - 2026-09-21

The first release: a static photography site generator that reads an offline library of originals and darktable XMP sidecars and writes static files.

### Added

- One binary: `exposer build <library>` runs the whole pipeline. The theme and schema are compiled in, and Hugo 0.166.0 is downloaded and checksum-verified on first use.
- Albums, tags, locations, a timeline, an "All" page, a Gear page and a Tags page, with a page for each photograph inside every listing it belongs to.
- JPEG and AVIF images in a content-addressed cache, byte-identical rebuilds, originals that never reach the published site, and a build that fails if a published photograph cannot be reached.

[Unreleased]: https://github.com/berb/exposer/compare/v0.3.3...HEAD
[0.3.3]: https://github.com/berb/exposer/compare/v0.3.2...v0.3.3
[0.3.2]: https://github.com/berb/exposer/compare/v0.3.1...v0.3.2
[0.3.1]: https://github.com/berb/exposer/compare/v0.3.0...v0.3.1
[0.3.0]: https://github.com/berb/exposer/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/berb/exposer/compare/v0.1.4...v0.2.0
[0.1.4]: https://github.com/berb/exposer/compare/v0.1.3...v0.1.4
[0.1.3]: https://github.com/berb/exposer/compare/v0.1.2...v0.1.3
[0.1.2]: https://github.com/berb/exposer/compare/v0.1.1...v0.1.2
[0.1.1]: https://github.com/berb/exposer/compare/v0.1.0...v0.1.1
[0.1.0]: https://github.com/berb/exposer/releases/tag/v0.1.0
