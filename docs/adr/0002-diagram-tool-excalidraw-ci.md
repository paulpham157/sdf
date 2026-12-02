# Diagram tool: move docs figures to Excalidraw with CI render

- Status: Proposed
- Date: 2026-12-02
- Supersedes: [0001-diagram-tool-excalidraw-vs-tldraw.md](0001-diagram-tool-excalidraw-vs-tldraw.md)

## Context

[ADR 0001](0001-diagram-tool-excalidraw-vs-tldraw.md) recommended keeping
tldraw while PNG export stayed manual. It said to revisit when a change
proposed headless render in CI, and at that point to prefer the Excalidraw
CLI over any tool that imports the tldraw SDK.

Issue [#348](https://github.com/paulpham157/sdf/issues/348) is that revisit.
This record is the decision that follows from a working prototype: one
figure (`12-claude-code-spans`) as `.excalidraw`, rendered with pinned
`@excalidraw/cli` 1.2.0, checked in the Docs workflow.

### Prototype findings

- `@excalidraw/cli` renders a local `.excalidraw` to PNG with an installed
  Chromium-family browser. No account and no API key. MIT licence.
- Token colors live in the source: canvas `#F6F1E8`, charcoal `#2F3640`,
  rust `#C65A2E`, secondary `#4E5864`, roughness `0`.
- The Docs contrast job still matches. Markdown keeps embedding the PNG.
  `img[src*="diagrams/"]` still gets the cream plate in dark mode. Axe
  `color-contrast` does not read PNG pixels; the plate CSS is unchanged.
- The landing page repository does not reference these files. No change
  there. Do not add `mkdocs-excalidraw` or any client-side Excalidraw
  widget: that would leave the plate rule and put a script on the static
  site.
- PNG bytes depend on the browser and CPU architecture. A Brave render on
  macOS differs from Playwright Chromium on Linux. CI runs `npm run check`
  (cream corner, matching width and height, successful render). Set
  `SDF_DIAGRAMS_STRICT=1` for a byte hash compare when refreshing a PNG
  on the same browser stack as the committed file.
- There is still no official `.tldr` → `.excalidraw` converter worth
  trusting for label placement. Redraw by hand (or treat a converter as a
  sketch only).

### Redraw cost (remaining fifteen)

ADR 0001 estimated about a day for all sixteen, from 252 shapes. The
prototype redrew the smallest span tree (10 shapes) as pretty-printed
JSON with the token palette. Remaining work is still about a day of
careful redraw plus review if someone works through the PNGs side by
side in the Excalidraw editor: the three span trees are short; tall
pipeline and relations figures take longer. Wrong flag wording is a doc
bug. Do not convert the other fifteen in the same change as the
toolchain.

## Decision drivers

1. Headless, reproducible PNG in CI beats hand export.
2. Do not import the tldraw SDK into this repository or into CI.
3. Readers still see a PNG. GitHub Markdown and the cream plate stay.
4. One authoring recipe once a figure moves; until then the index may
   list both extensions.
5. The Decisions UI graph is unrelated and stays data-driven.

## Considered options

1. Keep ADR 0001. Leave all sixteen as `.tldr` and hand-exported PNG.
2. Add a tldraw SDK / `@kitschpatrol/tldraw-cli` render in CI.
3. Adopt Excalidraw with CI render; convert figures gradually; keep PNG
   embeds; do not embed the Excalidraw editor on the docs site or landing
   page.

## Recommendation

Option 3. Supersede ADR 0001.

- New and converted figures are `.excalidraw` plus a PNG from
  `docs/diagrams` (`npm run render` / `npm run check`), scale 2, light
  theme, cream canvas, roughness 0.
- `12-claude-code-spans` is the first converted figure. Its `.tldr` may
  remain until a maintainer deletes it after review; the source line under
  the embed points at the `.excalidraw` file.
- Remaining `.tldr` pairs stay until each is redrawn. Do not add a second
  long-term recipe: when a figure next changes, convert it.
- Do not add `@kitschpatrol/tldraw-cli`, `@excalidraw/utils` as a Node
  renderer, or `mkdocs-excalidraw`.
- Do not embed Excalidraw on the docs site or the landing page.

## Consequences

- The Docs workflow gains a `diagrams` job that installs Playwright
  Chromium, runs `npm ci` and `npm run check` under `docs/diagrams`, and
  fails when render fails, the cream corner is wrong, or the PNG size
  drifts more than a small font-metric tolerance from the committed file.
- Contributors need Node 22+ and a browser (or Docker with Chromium) to
  refresh a PNG.
- Diffs of `.excalidraw` are readable JSON. Review still looks at the PNG.
- Full migration cost stays on the order of one careful day plus review,
  done figure by figure.

## Links

- Issue: <https://github.com/paulpham157/sdf/issues/348>
- Authoring: [dev-docs/diagrams.md](https://github.com/paulpham157/sdf/blob/main/dev-docs/diagrams.md)
- Prior record: [ADR 0001](0001-diagram-tool-excalidraw-vs-tldraw.md)
- Excalidraw CLI render: <https://plus.excalidraw.com/docs/cli/rendering>
