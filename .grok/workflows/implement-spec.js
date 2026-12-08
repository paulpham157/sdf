/**
 * ---
 * name: implement-spec
 * description: Execute a locked SPEC.md with /poteto-mode — implement, verify against real checks, report evidence
 * when_to_use: When a SPEC.md (or named spec) already exists and the user wants automatic build+verify via poteto-mode, not more grilling
 * phase: Locate -- Resolve the SPEC path and confirm it is readable
 * phase: Poteto -- One agent runs poteto-mode against that SPEC
 * phase: Report -- Summarize what shipped and how it was verified
 * ---
 */

const DEFAULT_SPECS = ["SPEC.md", "spec.md", "PRD.md", "prd.md"];

function pickSpecPath(args) {
  const candidates = [
    args?.spec,
    args?.path,
    args?.query,
    args?.objective,
  ].filter((v) => typeof v === "string" && v.trim());
  for (const c of candidates) {
    const t = c.trim().replace(/^["']|["']$/g, "");
    if (t && !t.includes("\n") && t.length < 512) return t;
  }
  return null;
}

async function resolveSpec(explicit) {
  if (explicit) {
    try {
      const text = await host.read(explicit);
      if (typeof text === "string" && text.length > 0) return { path: explicit, text };
    } catch {
      /* fall through */
    }
  }
  for (const name of DEFAULT_SPECS) {
    try {
      const text = await host.read(name);
      if (typeof text === "string" && text.length > 0) return { path: name, text };
    } catch {
      /* try next */
    }
  }
  return null;
}

export default async function implementSpec(args) {
  const explicit = pickSpecPath(args);
  const found = await resolveSpec(explicit);
  if (!found) {
    return [
      "No SPEC found.",
      "Pass a path: /implement-spec path/to/SPEC.md",
      "Or create one first with /grill-me → /to-spec (orchestrator: /ship).",
    ].join("\n");
  }

  const prompt = [
    "Read /Users/paulpham157/.grok/skills/poteto-mode/SKILL.md before anything else. Then follow /poteto-mode for this task.",
    `Goal: implement and verify the locked spec at \`${found.path}\`.`,
    "Read that SPEC file in full from disk (do not rely only on the excerpt below). Follow poteto-mode playbooks for feature (or the matching playbook).",
    "Do not re-grill or rewrite the SPEC unless a contradiction blocks progress; note blockers instead.",
    "Implement the smallest change that meets the SPEC. Verify against real runtime checks (tests, commands, or live surface).",
    "Do not use Matt /implement, ticket chopping, /swarm, or /arena.",
    "When done, report: what changed, evidence of verification (commands + outcomes), remaining gaps.",
    "",
    "SPEC path:",
    found.path,
    "",
    "SPEC (first 12000 chars for orientation; re-read the file for full text):",
    found.text.slice(0, 12000),
  ].join("\n");

  const run = await host
    .agent(prompt, {
      label: "Poteto/execute",
    })
    .wait();

  if (run.status !== "completed") {
    return [
      `## Poteto failed (${run.status})`,
      `SPEC: ${found.path}`,
      run.text || "no reason given",
      "",
      "Retry with /poteto-mode in a fresh chat, or /ship for the full pipeline.",
    ].join("\n");
  }

  const report = await host
    .agent(
      [
        "Write a short operator report (under 40 lines) for a completed poteto implement-spec run.",
        `SPEC path: ${found.path}`,
        "Keep headings: ## Done, ## Evidence, ## Gaps, ## Next (/blast-radius, /pr).",
        "Agent report follows:",
        run.text,
      ].join("\n"),
      { label: "Report/summary", readonly: true },
    )
    .wait();

  if (report.status === "completed") return report.text;
  return [`## Done (raw)`, `SPEC: ${found.path}`, "", run.text].join("\n");
}
