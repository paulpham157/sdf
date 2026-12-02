#!/usr/bin/env node
// Render every docs/diagrams/*.excalidraw to its sibling .png with the
// pinned @excalidraw/cli. --check writes to a temp file and fails when the
// committed PNG differs, or when a cream corner pixel is wrong.
//
// Needs Node 22+ and a local Chrome, Chromium, Edge, Brave, or Firefox.
// Set EXCALIDRAW_BROWSER_PATH when the CLI cannot find one.

import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import {
  existsSync,
  mkdtempSync,
  readdirSync,
  readFileSync,
  rmSync,
} from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { inflateSync } from "node:zlib";

const here = dirname(fileURLToPath(import.meta.url));
const check = process.argv.includes("--check");
// Plain --check (what CI runs): cream corner, width/height within a
// small font-metric tolerance of the committed PNG. Byte identity needs
// the same Chromium build; opt in with --strict or SDF_DIAGRAMS_STRICT=1.
const strict =
  process.argv.includes("--strict") || process.env.SDF_DIAGRAMS_STRICT === "1";
const scale = "2";
const theme = "light";
const padding = "16";

// Brand cream #F6F1E8.
const CREAM = [246, 241, 232];

function findBrowser() {
  if (process.env.EXCALIDRAW_BROWSER_PATH) {
    return process.env.EXCALIDRAW_BROWSER_PATH;
  }
  const candidates = [
    "/usr/bin/chromium",
    "/usr/bin/chromium-browser",
    "/usr/bin/google-chrome",
    "/usr/bin/google-chrome-stable",
    "/usr/bin/microsoft-edge",
    "/usr/bin/microsoft-edge-stable",
    "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
    "/Applications/Chromium.app/Contents/MacOS/Chromium",
    "/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
    "/Applications/Brave Browser.app/Contents/MacOS/Brave Browser",
    "/Applications/Firefox.app/Contents/MacOS/firefox",
  ];
  for (const path of candidates) {
    if (existsSync(path)) {
      return path;
    }
  }
  return null;
}

function pngMeta(buf) {
  if (buf.length < 24 || buf.subarray(0, 8).toString("binary") !== "\x89PNG\r\n\x1a\n") {
    throw new Error("not a PNG");
  }
  const width = buf.readUInt32BE(16);
  const height = buf.readUInt32BE(20);
  let offset = 8;
  let idat = Buffer.alloc(0);
  let colorType = null;
  let bitDepth = null;
  while (offset + 8 <= buf.length) {
    const len = buf.readUInt32BE(offset);
    const type = buf.toString("ascii", offset + 4, offset + 8);
    const data = buf.subarray(offset + 8, offset + 8 + len);
    if (type === "IHDR") {
      bitDepth = data[8];
      colorType = data[9];
    } else if (type === "IDAT") {
      idat = Buffer.concat([idat, data]);
    } else if (type === "IEND") {
      break;
    }
    offset += 12 + len;
  }
  if (colorType !== 6 || bitDepth !== 8) {
    return { width, height, corner: null, reason: `colorType=${colorType} bitDepth=${bitDepth}` };
  }
  const inflated = inflateSync(idat);
  const filter = inflated[0];
  if (filter < 0 || filter > 4) {
    return { width, height, corner: null, reason: `filter=${filter}` };
  }
  // First pixel of the first scanline: left and up neighbors are 0 for
  // every PNG filter, so the reconstructed samples equal the filtered
  // bytes at offsets 1..3 (RGBA).
  return {
    width,
    height,
    corner: [inflated[1], inflated[2], inflated[3]],
    reason: null,
  };
}

function sha256(buf) {
  return createHash("sha256").update(buf).digest("hex");
}

function renderOne(excalidrawPath, outPath, browser) {
  const bin = join(here, "node_modules", ".bin", "excalidraw");
  const ran = spawnSync(
    bin,
    [
      "render",
      excalidrawPath,
      "--out",
      outPath,
      "--scale",
      scale,
      "--theme",
      theme,
      "--padding",
      padding,
      "--browser-path",
      browser,
    ],
    { cwd: here, encoding: "utf8", env: process.env },
  );
  if (ran.status !== 0) {
    const err = new Error(`render exited ${ran.status}`);
    err.stdout = ran.stdout;
    err.stderr = ran.stderr;
    throw err;
  }
}

function main() {
  const browser = findBrowser();
  if (!browser) {
    console.error(
      "docs/diagrams: no browser found. Install Chromium or set EXCALIDRAW_BROWSER_PATH.",
    );
    process.exit(2);
  }
  process.env.EXCALIDRAW_BROWSER_PATH = browser;
  process.env.EXCALIDRAW_NO_UPDATE_NOTIFIER = "1";

  const files = readdirSync(here)
    .filter((name) => name.endsWith(".excalidraw"))
    .sort();
  if (files.length === 0) {
    console.error("docs/diagrams: no .excalidraw files");
    process.exit(2);
  }

  let failed = 0;
  const tmp = mkdtempSync(join(tmpdir(), "sdf-diagrams-"));
  try {
    for (const name of files) {
      const src = join(here, name);
      const pngName = name.replace(/\.excalidraw$/, ".png");
      const committed = join(here, pngName);
      const out = check ? join(tmp, pngName) : committed;

      try {
        renderOne(src, out, browser);
      } catch (err) {
        console.error(`docs/diagrams: render failed for ${name}`);
        if (err.stderr) {
          console.error(String(err.stderr).trim());
        }
        if (err.stdout) {
          console.error(String(err.stdout).trim());
        }
        failed++;
        continue;
      }

      const buf = readFileSync(out);
      let meta;
      try {
        meta = pngMeta(buf);
      } catch (err) {
        console.error(`docs/diagrams: ${pngName}: ${err.message}`);
        failed++;
        continue;
      }
      if (!meta.corner) {
        console.error(
          `docs/diagrams: ${pngName}: cannot sample cream corner (${meta.reason})`,
        );
        failed++;
        continue;
      }
      const [cr, cg, cb] = meta.corner;
      if (cr !== CREAM[0] || cg !== CREAM[1] || cb !== CREAM[2]) {
        console.error(
          `docs/diagrams: ${pngName}: corner RGB (${cr},${cg},${cb}) want cream (${CREAM.join(",")})`,
        );
        failed++;
        continue;
      }
      if (meta.width < 1000 || meta.width > 1300) {
        console.error(
          `docs/diagrams: ${pngName}: width ${meta.width} outside 1000–1300 (about 1152)`,
        );
        failed++;
        continue;
      }

      if (check) {
        if (!existsSync(committed)) {
          console.error(`docs/diagrams: missing committed ${pngName}`);
          failed++;
          continue;
        }
        const want = readFileSync(committed);
        let wantMeta;
        try {
          wantMeta = pngMeta(want);
        } catch (err) {
          console.error(`docs/diagrams: committed ${pngName}: ${err.message}`);
          failed++;
          continue;
        }
        // Font metrics can shift a few pixels across CPU architectures.
        const dw = Math.abs(wantMeta.width - meta.width);
        const dh = Math.abs(wantMeta.height - meta.height);
        if (dw > 32 || dh > 64) {
          console.error(
            `docs/diagrams: ${pngName}: render ${meta.width}x${meta.height} too far from committed ${wantMeta.width}x${wantMeta.height}`,
          );
          failed++;
          continue;
        }
        if (strict && sha256(buf) !== sha256(want)) {
          console.error(
            `docs/diagrams: ${pngName} bytes differ from render (re-run npm run render on the CI browser and commit the PNG)`,
          );
          failed++;
          continue;
        }
        console.log(
          `${pngName}: ok ${meta.width}x${meta.height}${strict ? " (strict)" : ""}`,
        );
      } else {
        console.log(`wrote ${pngName} ${meta.width}x${meta.height}`);
      }
    }
  } finally {
    rmSync(tmp, { recursive: true, force: true });
  }

  if (failed) {
    process.exit(1);
  }
}

main();
