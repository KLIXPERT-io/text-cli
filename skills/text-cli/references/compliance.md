# Compliance — is this advertising copy legally risky?

```bash
text compliance [text...]          # default policy: hwg
text compliance policies           # every policy and check, with its provision
```

**Reach for this when the user asks whether health advertising is allowed** — a doctor's, dentist's, clinic's or aesthetic practice's page, or a page selling a medicine, device or health product — or wants to avoid an Abmahnung. The `hwg` policy covers the German Heilmittelwerbegesetz: § 3 (irreführende Werbung) and § 11 (Werbeverbote außerhalb der Fachkreise).

Shared input/output rules are in [io.md](io.md). The byte offsets work exactly as in [lint.md](lint.md).

---

## A finding is a risk, not a verdict

Whether "heilt Rückenschmerzen" is unlawful depends on whether a study backs it, which no text check can see. **Never tell the user a text is illegal.** Report the provision (`law`), the `risk`, and the `suggestion`, and leave the call to them.

---

## Cost and credentials

| mode | cost | credential |
|---|---|---|
| `--offline` | free, local, no network — patterns only | none |
| default | one decision-model call per sentence, plus one for the page, through the Vercel AI Gateway; about 2 cents and 7 seconds for a 250-sentence page; cached 24h per sentence | `AI_GATEWAY_API_KEY` or `text config set ai_gateway.api_key` |

No key → `auth_missing` (exit 2). Do not retry; either tell the user which key is missing or run `--offline` and **say that only the pattern layer ran**. `data.cost_usd` is what the run paid; `meta.cached: true` means it paid nothing.

---

## Output shape

`data` per document: `id`, `language`, `policy`, `model` (empty under `--offline`), `findings[]`, `summary` (check → count), `risks` (`low`/`medium`/`high` → count), `highest_risk`, `total`, `sentences_checked`, `refusals`, `cost_usd`. A batch is a list of those under `data.documents`.

Each finding:

| field | meaning |
|---|---|
| `check` | stable id, derived from the provision: `hwg-3-2a` is § 3 Satz 2 Nr. 2 Buchst. a |
| `law` | the provision, cited in full |
| `title` | short German name |
| `risk` | `low`, `medium`, `high` |
| `source` | `pattern` (wording), `model` (the decision model), `both` |
| `probability` | the model's yes-probability, when it was asked |
| `message`, `suggestion` | German: why it is suspicious, what to change |
| `sentence`, `start`, `end`, `excerpt` | as in lint: byte offsets, `excerpt == text[start:end]` |

A `pattern` hit spans the phrase; a `model` finding spans its whole sentence; a page-level finding (`hwg-3-2c` disguised advertising, `hwg-11-1-12` aimed at children) without a pattern hit has `sentence: 0`, `start == end == 0` and an empty excerpt.

**`source: pattern` with `risk: low` and a low `probability`** means the model read the sentence and disagreed with the wording match — "Wir garantieren Ihnen einen Termin" is not a success guarantee. Mention it last, if at all.

---

## Flags

| flag | default | meaning |
|---|---|---|
| `--policy` | the only registered one (`hwg`) | which law |
| `--offline` | off | patterns only: no key, no cost |
| `--min-risk low\|medium\|high` | `low` | what to report |
| `--fail-on low\|medium\|high` | off | exit 1 when a reported finding reaches this risk (CI) |
| `--model` | config `compliance.model`, else `typesafe-ai/jev` | any decision model on the AI Gateway |
| `--concurrency` | 8 | calls in flight |
| `--timeout` | 30s | per call |

`--min-risk` and `--fail-on` filter a cached answer and never cost a call. Start a review with `--min-risk medium`; drop to `low` when the user wants everything.

---

## Workflow

```bash
text compliance --url https://praxis.example/leistungen --min-risk medium --output toon
```

1. Group the findings by `check`; lead with `high`.
2. For each, quote the `excerpt`, name the `law`, and give the `suggestion` in the user's language.
3. If the user wants the copy fixed, rewrite only the flagged spans, applying edits back-to-front by `start`, then re-run to confirm the risk dropped.

Limits to state when they matter:

- **German only.** English copy is `unsupported_language`; do not translate it to get a result.
- **§ 11 assumes the public as audience**, as on a practice website. Copy for Fachkreise is out of scope for § 11 (still in scope for § 3).
- **Pictures are not checked.** A before/after finding means the text announces such pictures; the pictures themselves need a human.
- **Not covered:** § 11 Abs. 1 Nr. 5 (pictures) and Nr. 8 (sales talks), Berufsrecht (§ 27 MBO-Ä), UWG beyond what § 3 HWG overlaps.
