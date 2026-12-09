/**
 * ---
 * name: implement-spec
 * description: Execute a locked SPEC (SPEC.md, specs/<slug>/SPEC.md, or ticket 123) with /poteto-mode — implement, verify against real checks, report evidence
 * when_to_use: When a SPEC already exists (file path, ticket 123, or issue URL) and the user wants automatic build+verify via poteto-mode, not more grilling
 * phase: Locate -- Resolve the SPEC ref and confirm it is readable
 * phase: Poteto -- One agent runs poteto-mode against that SPEC
 * phase: Report -- Summarize what shipped and how it was verified
 * ---
 */

const DEFAULT_SPECS = ["SPEC.md", "spec.md", "PRD.md", "prd.md"];
const ISSUE_REF = /^(?:ticket\s+#?(\d+)|#(\d+)|https:\/\/github\.com\/([^/\s]+\/[^/\s]+)\/issues\/(\d+))$/i;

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

async function readIssue(ref) {
  const m = ref.match(ISSUE_REF);
  if (!m) return null;
  const number = m[1] || m[2] || m[4];
  const repo = m[3] ? ` -R ${m[3]}` : "";
  const out = await host.run(`gh issue view ${number}${repo} --json number,title,body,url`).wait();
  if (out.exit?.code !== 0) return null;
  const issue = JSON.parse(out.text);
  return { path: issue.url, issue: issue.number, text: `# ${issue.title}\n\n${issue.body}` };
}

async function listSpecDirs() {
  const names = [];
  try {
    let page = await host.list("specs");
    while (page) {
      names.push(...page);
      page = typeof page.next === "function" ? await page.next() : null;
    }
  } catch {
    return [];
  }
  const found = [];
  for (const name of names) {
    const path = `specs/${String(name).replace(/\/$/, "")}/SPEC.md`;
    try {
      if ((await host.read(path)).length > 0) found.push(path);
    } catch {
      /* not a spec dir */
    }
  }
  return found;
}

async function resolveSpec(explicit) {
  if (explicit && ISSUE_REF.test(explicit)) return readIssue(explicit);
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
  const specs = await listSpecDirs();
  if (specs.length === 1) return { path: specs[0], text: await host.read(specs[0]) };
  if (specs.length > 1) return { ambiguous: specs };
  return null;
}

export default async function implementSpec(args) {
  const explicit = pickSpecPath(args);
  const found = await resolveSpec(explicit);
  if (found?.ambiguous) {
    return ["Several SPECs found; pass one:", ...found.ambiguous.map((p) => `- /implement-spec ${p}`)].join("\n");
  }
  if (!found) {
    return [
      "No SPEC found.",
      "Pass a path or ticket: /implement-spec path/to/SPEC.md | ticket 12 | https://github.com/<owner>/<repo>/issues/12",
      "Or create one first with /grill-me → /to-spec (orchestrator: /ship).",
    ].join("\n");
  }

  const prompt = [
    "Read /Users/paulpham157/.grok/skills/poteto-mode/SKILL.md before anything else. Then follow /poteto-mode for this task.",
    `Goal: implement and verify the locked spec at \`${found.path}\`.`,
    found.issue
      ? `Read that SPEC ticket in full with \`gh issue view ${found.path} --json title,body,comments\` (do not rely only on the excerpt below). Call it ticket ${found.issue}. The PR body gets \`Closes #${found.issue}\`. Speak the pull request as PR#<n>. Follow poteto-mode playbooks for feature (or the matching playbook).`
      : "Read that SPEC file in full from disk (do not rely only on the excerpt below). Follow poteto-mode playbooks for feature (or the matching playbook).",
    "Do not re-grill or rewrite the SPEC unless a contradiction blocks progress; note blockers instead.",
    "Implement the smallest change that meets the SPEC. Verify against real runtime checks (tests, commands, or live surface).",
    "Do not use Matt /implement, ticket chopping, or /arena. Build with one agent; /swarm is only for parallel checks.",
    "When done, report: what changed, evidence of verification (commands + outcomes), remaining gaps.",
    "",
    "SPEC ref:",
    found.path,
    "",
    "SPEC (first 12000 chars for orientation; re-read the source for full text):",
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
