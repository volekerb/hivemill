# Reference analysis contract

The helper creates `analysis.json` with status `pending_review`. Preserve schemaVersion,
referenceId and target. Fill the fields below; add no observations from unseen frames.
Keep `manifest.json` as the immutable extraction record. Analysis can be revised separately.

```json
{
  "schemaVersion": 1,
  "referenceId": "sha256:<from manifest>",
  "status": "analyzed",
  "target": "product and user problem",
  "sourceContext": {"url": null, "creator": null, "title": null, "publishedAt": null},
  "inspectedEvidence": ["frame-001"],
  "observations": [{
    "id": "O1", "kind": "observed", "confidence": "high",
    "evidence": ["frame-001"], "statement": "Describe what is actually visible."
  }],
  "ideas": [{
    "id": "I1", "observations": ["O1"], "title": "Pattern to consider",
    "problem": "A specific user problem", "adaptation": "How it could work here",
    "benefitHypothesis": "Expected improvement, not a measured result",
    "requirements": ["API data or native component needed"],
    "effort": "medium", "effortReason": "Explain scope and uncertainty",
    "risks": ["Accessibility, density, performance or workflow tradeoff"],
    "counterargument": "Why we might reject this", "cheaperAlternative": "Simpler option",
    "experiment": "Small reversible prototype",
    "successCriterion": "Observable test of the hypothesis",
    "recommendation": "explore", "ownerDecision": "unreviewed"
  }],
  "unknowns": ["What the video and target docs do not establish"],
  "verdict": "Explore / park / reject, with reasons"
}
```

Allowed observation kinds: observed, inferred. Unknowns belong in unknowns.
Allowed recommendations: explore, park, reject. An explore recommendation is not approval.
Allowed owner decisions: unreviewed, approved-to-prototype, parked, rejected; only update
from an actual owner response. Record that response in the report with its date.

Write `analysis.md` for a person who has not seen the conversation:

1. **Verdict:** two sentences about relevance, not praise for the source.
2. **Provenance:** creator, original URL, dates, source hash, access/coverage limits.
3. **Storyboard:** evidence ID, timestamp, linked frame/clip, visible state and transition.
4. **Patterns:** navigation, information hierarchy, typography estimates, density, feedback,
   motion. Separate observed facts, inference and unknowns. Omit unsupported categories.
5. **Ideas worth discussing:** up to three, covering every field in the JSON contract.
6. **What to leave behind:** unsuitable patterns or missing evidence; recommend nothing if needed.
7. **Next experiment and discussion question:** proposal only, not a dispatched task.

For a supplemental clip/frame, add an evidence entry to analysis.json with a unique ID,
relative file path, start/end seconds, extraction command and inspection method. Exact
animation duration must come from timed playback or frame-by-frame inspection, not guesses.

Before delivery, parse JSON with an available JSON tool. Check that evidence files exist,
observation references resolve, no more than three ideas are included, and the report agrees
with the structured findings. Do not replace missing evidence with confident prose.
