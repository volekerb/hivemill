# Pilot project numbers (G-075 SC4)

The standalone runner pilot on the pilot project, next to the team that worked on it before.

| Team | PRs merged | Median minutes, open to merge | 75th percentile minutes, open to merge | Median lines changed | $/task | Rounds per task |
|---|---|---|---|---|---|---|
| hivemill pilot (2026-11-26 to 2026-12-07) | 35 | 18 | 100 | 67 | pending: from the pilot runner report | pending: from the pilot runner report |
| old team (2026-11-11 to 2026-11-25) | 570 | 44 | 126 | 133.5 | pending: from the pilot runner report | pending: from the pilot runner report |

## Method

- Source: the pilot project's merged PRs on GitHub (creation and merge times, head branch, additions, deletions), read on 2026-12-07. Dates are UTC and the ranges include both ends.
- hivemill pilot: head branch `factory/t-00NN` and created on or after 2026-11-26. The last merge counted is 2026-12-07 13:32.
- old team: every PR merged in its range, whatever its branch name.
- The two rows are selected differently (the pilot by branch name and creation date, the old team by merge date), which can skew the PR count, minutes and lines.
- Pilot PRs still unmerged at the read are left out, so slow ones are missing and the pilot's minutes may be biased downward.
- Minutes run from PR creation to merge, rounded to whole numbers. Lines changed are additions plus deletions. The 75th percentile uses linear interpolation.
- The numbers do not adjust for differences in task size or kind between the two periods, which are also of different length.
