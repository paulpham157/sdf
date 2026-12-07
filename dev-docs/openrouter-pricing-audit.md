# OpenRouter pricing audit (#435)

Read-only audit of `internal/pricing/openrouter.json` (OpenRouter snapshot,
`retrieved_at` 2026-11-10) against vendor price pages read on **2026-12-07**.
No pricing row or pricing code was changed. Changing an already-priced row
alters historical computed costs, so that is the owner's call.

Reproduce from the repo root (no network needed):

```bash
go run ./tools/pricingaudit -format markdown   # or text / json
go test ./tools/pricingaudit
```

The tool reads the bundle and `tools/pricingaudit/official.json`, a checked-in
table of official prices (USD per 1M tokens) with a source URL and retrieval
date per entry. It compares input, output and cache read, uses the
short-context tier where a vendor tiers by prompt length, and flags a row when
its worst field differs by strictly more than 2x in either direction.

## Result

| Metric | Rows |
| --- | ---: |
| Bundled rows | 465 |
| With an official source (in `official.json`) | 130 |
| Differ by more than 2x | 8 (6 bundled too low, 2 too high) |
| Official price varies by time | 8 (6 DeepSeek peak/off-peak, 2 Google scheduled change) |
| No official source / unverified | 335 |
| Rows with `pricing.overrides` (base rate compared) | 83 |

The other 122 sourced rows are within 2x of the vendor price. Anthropic (32 rows),
OpenAI (53), xAI (6) and MiniMax (2) rows are all within 2x of their pages,
standard and batch.

### Rows more than 2x off

| Row | Worst field (bundled vs official, per 1M) | Ratio | Direction |
| --- | --- | ---: | --- |
| `z-ai/glm-5.2` | input $0.009 vs $1.40; cache read $0.008 vs $0.26 | 156x | too low |
| `deepseek/deepseek-v4.1-flash`, `-1017` | input $0.006 vs $0.15 off-peak ($0.30 peak) | 25x | too low |
| `z-ai/glm-5.3` | input $0.0699 vs $1.40; output $1.40 vs $4.40 | 20x | too low |
| `deepseek/deepseek-v4-flash` | cache read $0.0182 vs $0.003; output $0.182 vs $0.60 | 6.1x | too high on cache, too low on output |
| `deepseek/deepseek-v4-pro-0813` | input $0.111 vs $0.66 off-peak ($1.32 peak) | 5.9x | too low |
| `deepseek/deepseek-v4-flash-vision-exp` | cache read $0.014 vs $0.006 peak | 2.3x | too high |
| `deepseek/deepseek-v4-pro` | output $1.91 vs $3.96 peak | 2.1x | too low |

`z-ai/glm-5.3-flash`, `-flashx` and `-flashx-legal` match Z.AI. The legacy
DeepSeek names `deepseek-v4-flash` and `-vision-exp` are billed at the V4.1
Flash price per the DeepSeek page footnote. `gemini-4-argon` is exactly 2x low
and is not flagged (strict threshold). Rows differing only on cache read
matter little in dollars; input and output dominate session cost.

### Time-varying official prices

- DeepSeek (6 rows): peak is 01:00-04:00 and 06:00-10:00 UTC Mon-Fri, excluding
  Chinese public holidays. Off-peak is half of peak. For these rows `official.json`
  keeps the off-peak rate as the base and the peak rate as a variant, and the
  tool reports the nearest one.
- Google `gemini-3.6-flash`, `gemini-3.8-flash`: $0.75 / $3.75 per 1M through
  2026-12-31, doubling from 2027-01-01. Bundled rows are within 1.1x of the
  current price.

### No official source (335 rows)

Counts by group are in the tool output. Reasons recorded in `official.json`:

- Open-weight and small-vendor models have no first-party API price.
- `~vendor/*-latest` floating aliases have no price of their own (19).
- Not readable on 2026-12-07 from a plain fetch: Moonshot/Kimi (price tables
  render client-side, empty), Mistral (static page lists consumer plans only),
  Amazon Nova (unresolved price placeholders), Alibaba Qwen (region- and
  tier-specific page, not mapped).
- Models missing from the vendor page now (older Gemini, `gpt-4-turbo`,
  `gpt-5.x-codex`, `-pro` variants, DeepSeek V3.x) and `:batch` rows where the
  vendor page gives no batch table (Google, DeepSeek, xAI).

These are "unverified", not "correct".

## Sources (all read 2026-12-07)

| Vendor | URL | Used for |
| --- | --- | --- |
| Anthropic | https://platform.claude.com/docs/en/about-claude/pricing | 16 models, standard and batch (32 rows) |
| OpenAI | https://developers.openai.com/api/docs/pricing | 26 models, standard and batch (53 rows) |
| xAI | https://docs.x.ai/docs/models | grok-4.20 to grok-4.7, under-200k tier |
| Z.AI | https://docs.z.ai/guides/overview/pricing | GLM-4.5 to GLM-5.3 |
| DeepSeek | https://api-docs.deepseek.com/quick_start/pricing | V4.1 Flash, V4 Pro |
| Google | https://ai.google.dev/gemini-api/docs/pricing | 18 rows, paid tier standard |
| MiniMax | https://platform.minimax.io/docs/guides/pricing | M3, M3.1 Flash |

Each `official.json` entry repeats its source URL and date. Pages not readable
are listed above; no price was invented. Vendor pages change; re-check before
trusting a row after this date.

## Policy options

**(a) Official vendor rate.** Price a model at the vendor's published rate.
Accurate where one exists. Needs a maintained, sourced table, and does not
cover open-weight or aggregator-only models.

**(b) Documented cheapest endpoint.** Keep the OpenRouter model-level rate and
say plainly that it is the cheapest endpoint. Simple and complete, but it is a
floor, not a cost: it is up to 156x low here and silently so.

**(c) Unknown when sources disagree.** Report no cost when the official page
and the bundled rate differ by more than 2x, or when the vendor has peak and
off-peak prices. Never wrong, but sessions on affected models lose a cost.

## Recommendation

Use **(a) where a first-party page gives one rate, (c) where the vendor has
peak/off-peak rates or a first-party page disagrees with the bundle by more than
2x and nothing sourced replaces it, and (b) only as the labelled fallback for
models with no first-party price.**

Why: the mismatch is narrow, not systemic. All 8 flagged rows are Z.AI or
DeepSeek, and the 122 other sourced rows agree with vendors. A blanket switch to
(a) or (c) would rewrite many good rows; keeping (b) everywhere keeps the 20-156x
understatement. The hybrid fixes the bad rows and keeps the rest.

Decisions that stay with the owner (not done here): whether to replace or
unprice the 8 rows (this changes historical costs), and which DeepSeek rate to
use if it is priced (peak, off-peak, or unknown). Rows added by the existing
sourced-price path (`internal/pricing/sourced.go`) already follow (a).
