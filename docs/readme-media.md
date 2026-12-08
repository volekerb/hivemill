# README media slots

The README is laid out so its images can be replaced without touching the layout. Each slot is marked in
`README.md` with an HTML comment starting `SLOT:`.

| Slot | Where | What to change | Size and format |
|---|---|---|---|
| `SLOT:HERO` | Under the nav links | The tour link, image path and alt text; retain the adjacent static alternatives | Current seeded-console GIF at 860 px wide, with links to light and dark Home PNGs |
| `SLOT:GALLERY` | The console section | The seven page images in the table (same pattern as the hero) and their alt text | Light and dark PNG per page, shown at 280 px wide |

Rules for a swap:

- Change file paths, URLs and alt text only. Do not move, add or remove blocks, and keep the `width` attributes.
- Screenshots come from demo fixtures ([images/README.md](images/README.md)), never from real data.
- Keep light and dark files for gallery screenshots. The animated hero has explicit static light and dark alternatives.
