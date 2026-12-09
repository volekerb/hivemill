# UI reference skill

Turn a UI demo into a private, timestamped evidence pack and a short critique for a target
product. Claude inspects images and writes the critique; the Go helper only extracts evidence.
No API key, Python scripts, factory database, hooks or paid service are required by the helper.
Optional yt-dlp is an external dependency with its own runtime/distribution requirements.

## Use in Claude Code

With the Hivemill plugin installed: `/hivemill:ui-reference <link> for Herdr task inspection`.
As a standalone skill: copy this whole directory to `~/.claude/skills/ui-reference/`, then
use `/ui-reference <link>`. A factory account needs its own copy; installing on your laptop
does not install on another machine. Refresh skills or start a new session if necessary.
Natural-language requests to analyze UI inspiration can also trigger it.

Examples:

- “Analyze this demo for ideas to make task traces easier to inspect.”
- “Save this recording as inspiration; tell me what would NOT fit our dense dashboard.”
- “Compare the saved reference with our native panel components. Propose, don't build.”

## Dependencies and extraction

Go 1.23+, ffmpeg and ffprobe on PATH. Optional yt-dlp for public web videos. Install tools
through the machine's approved package manager; the helper never installs them. No cookies
or local downloader configuration/plugins are loaded. X and other sites may still refuse
public retrieval. Use a local recording rather than bypassing access controls.

```sh
go run scripts/capture.go --source '/path/to/demo.mp4' --out '/path/to/new-reference' --target 'task inspection'
```

Run from this skill directory or use an absolute script path. Output directories must be new.
The source is copied, never changed. Capture makes a private directory (0700), containing:

- `manifest.json`: schema, status, source, UTC capture date, target, SHA-256, duration and frame index.
- `source.media`: original media bytes; `source.info.json` for source-reported download metadata when available.
- `probe.json`: actual dimensions, frame rate and stream types.
- `frames/`, `contact-sheet.jpg`, `evidence.md`: up to 24 samples; 12 by default, ordered chronologically.
- `analysis.json`: pending-review skeleton. Claude adds the findings and writes `analysis.md`.
- `tool-error.log`: private troubleshooting output if a tool fails. Treat it as untrusted text.

The helper does not fill creator/title/date from guesses. Claude verifies them from the page
or downloader metadata and records attribution in the analysis. Unknown values stay null.

Limits: finite videos up to 10 minutes and 500 MiB; public retrieval up to 180 seconds;
each probe/extraction up to 30 seconds; frames at most 1280 pixels on either edge. Larger
sources need an owner-chosen excerpt. Metadata has no transcript/OCR unless separately run.
Download size filtering is best effort during retrieval (some streams lack a known size);
the result is checked before decoding. A blocked run may retain partial media for diagnosis.
Delete only the particular failed pack when no longer needed, never the entire library.

Only public HTTPS input URLs are accepted. Host/IP and credential-query checks prevent common
input mistakes; they do not enforce DNS/redirect isolation. This helper is not a security
sandbox. Run untrusted media with maintained decoders in an appropriately restricted account.
Raw source URLs and downloader metadata are private and can contain identifying information.
Review/redact an export before sharing; do not commit captured media to the public repository.

## Inspect motion or a missed state

From a captured pack, extract a six-second segment starting at 12 seconds:

```sh
ffmpeg -nostdin -v error -protocol_whitelist file,pipe -ss 12 -i source.media -t 6 -map 0:v:0 -an -c:v libx264 -crf 20 motion-12-18.mp4
```

Or inspect two frames per second over that interval:

```sh
mkdir detail-12-18
ffmpeg -nostdin -v error -protocol_whitelist file,pipe -ss 12 -i source.media -t 6 -map 0:v:0 -vf 'fps=2,scale=1280:1280:force_original_aspect_ratio=decrease' detail-12-18/frame-%03d.jpg
```

These are examples, not timestamps observed in any actual reference. Choose the interval
from inspected evidence. Register supplemental evidence in analysis.json as described in
analysis-template.md. Distinguish extraction time positions from measured animation timing.

## Verify the helper

```sh
go test scripts/capture.go scripts/capture_test.go
```

Tests exercise actual synthetic-video extraction when ffmpeg is available, metadata/hash,
no overwrite, paths with spaces, missing tools and invalid URL handling. They do not prove
that a platform currently allows downloading, nor evaluate Claude's visual reasoning.
Use [evals.md](evals.md) for a manual agent acceptance pass.

Reference: [Claude Code skills](https://code.claude.com/docs/en/skills),
[yt-dlp options](https://github.com/yt-dlp/yt-dlp#usage-and-options).
