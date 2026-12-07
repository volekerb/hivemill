# Images

## Console screenshots (`obs-v2/`)

The README shows these. They come from demo fixtures only, never from real data. A Go test re-shoots them when
`OBS_SHOTS` names the output directory and `CHROME` a `chrome-headless-shell` binary:

```
OBS_SHOTS="$PWD/docs/images/obs-v2" CHROME=/path/to/chrome-headless-shell go -C go test -count=1 -run 'TestObs.*Screens' ./internal/hm
```

The headless browser draws no text without fonts: install `fontconfig` and `fonts-dejavu-core` first (Debian/Ubuntu
package names).

## Old web UI screenshots

The other PNG files here (including `hero.png`, `social-preview.png`, `before/` and `after/`) show the web UI of the
old chain, which was removed with its screenshot scripts. They are kept as a record and cannot be regenerated.

## Wordmark

`wordmark-light.svg` (dark text, for light backgrounds) and `wordmark-dark.svg` (light text, for dark backgrounds) are
the Hivemill wordmark: a three-cell honeycomb mark (one filled cell) and the name, 360x80. They are hand-written,
self-contained SVG (no external fonts, images or links) with identical geometry; only the colours differ. The name is
converted to paths from DejaVu Sans Bold (Bitstream Vera / DejaVu licence, which allows embedding and modification), so
it renders the same offline without any installed font.
Embed them with a `<picture>` that switches on `prefers-color-scheme`.
