# OpenRouter pricing audit (#435)

Audit of `internal/pricing/openrouter.json` (OpenRouter snapshot,
`retrieved_at` 2026-11-10) against vendor price pages read on **2026-12-07**.
The [decision](#decision-owner-approved) below replaced two Z.AI rows with the
official rate and removed six DeepSeek rows. The counts in this note are the
audit after that change.

Reproduce from the repo root (no network needed):

```bash
make pricing-audit                             # text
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
| Bundled rows | 459 |
| With an official source (in `official.json`) | 124 |
| Differ by more than 2x | 0 |
| Official price varies by time | 2 (Google scheduled change) |
| No official source / unverified | 335 |
| Rows with `pricing.overrides` (base rate compared) | 83 |

All 124 sourced rows are within 2x of the vendor price. Anthropic (32 rows),
OpenAI (53), xAI (6) and MiniMax (2) rows are all within 2x of their pages,
standard and batch. `z-ai/glm-5.2` and `z-ai/glm-5.3` match the Z.AI page
($1.40 / $0.26 / $4.40 per 1M). `z-ai/glm-5.3-flash`, `-flashx` and
`-flashx-legal` match Z.AI. `gemini-4-argon` is exactly 2x low and is not
flagged (strict threshold).

### Rows more than 2x off

None.

### Time-varying official prices

- DeepSeek peak/off-peak (six ids) is not in the bundle. `official.json` keeps
  the off-peak rate as the base and the peak rate as a variant, with
  `"unpriced": true`, so the tool does not warn that the ids are missing and
  fails if one of them is priced again. Peak is 01:00-04:00 and 06:00-10:00 UTC
  Mon-Fri, excluding Chinese public holidays. Off-peak is half of peak. The
  legacy names `deepseek-v4-flash` and `-vision-exp` are billed at the V4.1
  Flash price per the DeepSeek page footnote.
- Google `gemini-3.6-flash`, `gemini-3.8-flash`: $0.75 / $3.75 per 1M through
  2026-12-31, doubling from 2027-01-01. Bundled rows are within 1.1x of the
  current price. These are the two time-varying rows the tool still reports.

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
floor, not a cost: on the pre-change snapshot it was up to 156× low, and
silently so.

**(c) Unknown when sources disagree.** Report no cost when the official page
and the bundled rate differ by more than 2x, or when the vendor has peak and
off-peak prices. Never wrong, but sessions on affected models lose a cost.

## Recommendation

Use **(a) where a first-party page gives one rate, (c) where the vendor has
peak/off-peak rates or a first-party page disagrees with the bundle by more than
2x and nothing sourced replaces it, and (b) only as the labelled fallback for
models with no first-party price.**

Why: the mismatch was narrow, not systemic. The read-only pass flagged 8 rows,
all Z.AI or DeepSeek, and the other 122 sourced rows agreed with vendors. A
blanket switch to (a) or (c) would have rewritten many good rows; keeping (b)
everywhere would have kept the 20–156× understatement. The hybrid fixes the
bad rows and keeps the rest.

The owner approved that hybrid. See [Decision](#decision-owner-approved).
Rows added by the existing sourced-price path (`internal/pricing/sourced.go`)
already follow (a).

## Decision (owner-approved)

Official vendor rate where a first-party page gives one single rate; unknown
for DeepSeek peak/off-peak rows and for rows off by more than 2× with no
sourced replacement; OpenRouter's cheapest-endpoint rate only as a labelled
fallback, and that fallback is a floor.

What changed:

- `z-ai/glm-5.2` and `z-ai/glm-5.3` use the official Z.AI rates, $1.40 input /
  $0.26 cached input / $4.40 output per 1M
  (https://docs.z.ai/guides/overview/pricing, checked 2026-12-07). On the
  bundled table and after `sdf prices refresh`, `price_source` is that URL
  and `price_date` is `2026-12-07T00:00:00Z`. The written cache file stays
  the OpenRouter snapshot; the official rates are applied when that cache is
  loaded. A `--prices` catalog overrides those rates and is not relabeled.
  Official GLM rows keep only the three official rates, with no leftover
  OpenRouter overrides or extra price keys.
- These six ids are absent from the bundle and price as `unknown` (no USD),
  including after refresh if a cache snapshot brings them back:
  `deepseek/deepseek-v4.1-flash`, `deepseek/deepseek-v4.1-flash-1017`,
  `deepseek/deepseek-v4-flash`, `deepseek/deepseek-v4-flash-vision-exp`,
  `deepseek/deepseek-v4-pro`, `deepseek/deepseek-v4-pro-0813`. They stay
  unknown after refresh unless a `--prices` catalog contains them. Their
  peak and off-peak numbers stay in `official.json` with `"unpriced": true`.
  A bare unpriced DeepSeek id stays unknown even when another catalog row
  has the same suffix.
- `~z-ai/glm-latest` keeps the OpenRouter cheapest-endpoint rate and is
  labelled as that fallback, not an official vendor rate. It is not one of
  the official GLM rows. `price_source` stays the OpenRouter models URL. A
  `--prices` file that contains the id is not given that note.
- `:batch` rows and other `~` aliases were left as published.
- `make pricing-audit` exits 1, after printing the report, when any row with an
  official source drifts by more than the threshold, or when an unpriced id is
  priced in the bundle. Exit 0 when none do. Exit 2 for bad input. The tool
  does not use the network.

The audit now reports 0 rows over 2×. Bundled rows are 459 (was 465). Rows
with an official source are 124 (was 130). The 6 DeepSeek rows are
intentionally unpriced. The only time-varying rows still in the bundle are the
2 Google scheduled-change rows. 335 rows still have no official source.
