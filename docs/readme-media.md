# README media slots

The README is laid out so its images can be replaced without touching the layout. Each slot is marked in
`README.md` with an HTML comment starting `SLOT:`.

| Slot | Where | What to change | Size and format |
|---|---|---|---|
| `SLOT:HERO` | Under the nav links | The two paths in the `<picture>` (light in `img src`, dark in `source srcset`) and the `alt` text | Light and dark PNG of the console's Home page, shown at 860 px wide |
| `SLOT:GALLERY` | The console section | The seven page images in the table (same pattern as the hero) and their alt text | Light and dark PNG per page, shown at 280 px wide |

Rules for a swap:

- Change file paths, URLs and alt text only. Do not move, add or remove blocks, and keep the `width` attributes.
- Screenshots come from `python3 ci/screenshots.py` ([images/README.md](images/README.md)) or the demo seed
  (fictional demo data), never from real data.
- Keep a light and a dark file for each image so the `prefers-color-scheme` switch keeps working.
