/**
 * ---
 * name: implement-spec
 * description: Execute a locked SPEC (SPEC.md, specs/<slug>/SPEC.md, or ticket 123) with two agents. A test-writer agent commits the failing tests and that commit is sealed. A /poteto-mode agent then makes them pass in production code, and the seal is checked before the report
 * when_to_use: When a SPEC already exists (file path, ticket 123, or issue URL) and the user wants automatic build+verify via poteto-mode, not more grilling. Args are a path or a ticket, or {"spec": "...", "repo": "the checkout, when it is not the workspace folder"}
 * phase: Locate -- Resolve the SPEC ref and the git checkout
 * phase: Test -- A test-writer agent commits the failing tests, and that commit is sealed
 * phase: Poteto -- A second agent runs poteto-mode on production code, then the seal is checked
 * phase: Report -- Summarize what shipped and how it was verified
 * ---
 */

const DEFAULT_SPECS = ["SPEC.md", "spec.md", "PRD.md", "prd.md"];
const ISSUE_REF = /^(?:ticket\s+#?(\d+)|#(\d+)|https:\/\/github\.com\/([^/\s]+\/[^/\s]+)\/issues\/(\d+))$/i;
const TOOLKIT = "/Users/paulpham157/Downloads/softwaredecisionfabric/orca-e2b-grok";
const HOST_TEST_WRITER = "/Users/paulpham157/.grok/agents/test-writer.md";

function q(s) {
  return `'${String(s).replace(/'/g, `'\\''`)}'`;
}

async function sh(cmd) {
  const out = await host.run(cmd).wait();
  return { code: out.exit?.code ?? null, text: (out.text ?? "").trim() };
}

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

function pickDir(args) {
  return typeof args?.repo === "string" && args.repo.trim() ? args.repo.trim().replace(/\/+$/, "") : ".";
}

function under(dir, path) {
  return dir === "." || path.startsWith("/") ? path : `${dir}/${path}`;
}

async function readIssue(ref, dir) {
  const m = ref.match(ISSUE_REF);
  if (!m) return null;
  const number = m[1] || m[2] || m[4];
  const repo = m[3] ? ` -R ${m[3]}` : "";
  const out = await sh(`cd ${q(dir)} && gh issue view ${number}${repo} --json number,title,body,url`);
  if (out.code !== 0) return null;
  const issue = JSON.parse(out.text);
  return { path: issue.url, issue: issue.number, text: `# ${issue.title}\n\n${issue.body}` };
}

async function listSpecDirs(dir) {
  const names = [];
  try {
    let page = await host.list(under(dir, "specs"));
    while (page) {
      names.push(...page);
      page = typeof page.next === "function" ? await page.next() : null;
    }
  } catch {
    return [];
  }
  const found = [];
  for (const name of names) {
    const path = under(dir, `specs/${String(name).replace(/\/$/, "")}/SPEC.md`);
    try {
      if ((await host.read(path)).length > 0) found.push(path);
    } catch {
      /* not a spec dir */
    }
  }
  return found;
}

async function readSpec(path) {
  try {
    const text = await host.read(path);
    if (typeof text === "string" && text.length > 0) return { path, text };
  } catch {
    /* not there */
  }
  return null;
}

async function resolveSpec(explicit, dir) {
  if (explicit && ISSUE_REF.test(explicit)) return readIssue(explicit, dir);
  if (explicit) {
    const found = (await readSpec(under(dir, explicit))) ?? (dir === "." ? null : await readSpec(explicit));
    if (found) return found;
  }
  for (const name of DEFAULT_SPECS) {
    const found = await readSpec(under(dir, name));
    if (found) return found;
  }
  const specs = await listSpecDirs(dir);
  if (specs.length === 1) return readSpec(specs[0]);
  if (specs.length > 1) return { ambiguous: specs };
  return null;
}

async function findCheckout(dir) {
  const root = await sh(`git -C ${q(dir)} rev-parse --show-toplevel`);
  if (root.code !== 0) return null;
  const head = await sh(`git -C ${q(root.text)} rev-parse HEAD`);
  if (head.code !== 0) return null;
  return { root: root.text, base: head.text };
}

async function findToolkit(root) {
  for (const dir of [`${root}/../orca-e2b-grok`, TOOLKIT]) {
    if ((await sh(`test -f ${q(`${dir}/scripts/test-seal.py`)}`)).code === 0) return dir;
  }
  return null;
}

async function sealTestCommit(root, base, toolkit) {
  const count = await sh(`git -C ${q(root)} rev-list --count ${base}..HEAD`);
  if (count.text !== "1") {
    return { error: `The test-writer left ${count.text || "an unknown number of"} commits on top of ${base.slice(0, 7)}. The seal takes exactly one test commit.` };
  }
  const sha = (await sh(`git -C ${q(root)} rev-parse HEAD`)).text;
  if (!toolkit) {
    return { sha, line: `none. test-seal.py is not on this machine, so nothing checks the test paths of ${sha}.` };
  }
  const branch = (await sh(`git -C ${q(root)} rev-parse --abbrev-ref HEAD`)).text;
  const file = `${toolkit}/artifacts/handoffs/${branch.replace(/[^A-Za-z0-9._-]+/g, "-")}.test-seal`;
  const out = await sh(
    `mkdir -p ${q(`${toolkit}/artifacts/handoffs`)} && python3 ${q(`${toolkit}/scripts/test-seal.py`)} seal --repo ${q(root)} --commit ${sha} --out ${q(file)}`,
  );
  if (out.code !== 0 || !out.text.includes(`SEAL ${sha}`)) {
    return { sha, error: `The test commit ${sha} was not sealed. A NOT-TEST line names a path that is not a test path.\n${out.text}` };
  }
  return { sha, file, line: `${out.text} (${file})` };
}

async function checkSeal(root, seal, toolkit) {
  if (!seal.file) return null;
  const out = await sh(`python3 ${q(`${toolkit}/scripts/test-seal.py`)} check --repo ${q(root)} --seal ${q(seal.file)}`);
  if (out.code === 0 && out.text.startsWith("OK ")) return { ok: true, text: out.text };
  return { ok: false, text: out.text || `the seal check printed nothing (exit ${out.code})` };
}

function sealSection(seal, check) {
  const lines = ["## Seal", `Test commit: ${seal.line}`];
  if (check?.ok) lines.push(`Check: ${check.text}`);
  if (check && !check.ok) {
    lines.push("Check: FAILED. A test path differs from the sealed commit. Put it back as that commit has it before a PR.", "```", check.text, "```");
  }
  return lines.join("\n");
}

export default async function implementSpec(args) {
  const dir = pickDir(args);
  const explicit = pickSpecPath(args);
  const found = await resolveSpec(explicit, dir);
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
  const checkout = await findCheckout(dir);
  if (!checkout) {
    return [
      "No git checkout with a commit here.",
      "/implement-spec seals the test-writer's commit before production code changes, so it runs inside a git repo that has at least one commit.",
    ].join("\n");
  }
  const { root, base } = checkout;
  const toolkit = await findToolkit(root);

  const readSpecLine = found.issue
    ? `Read that SPEC ticket in full with \`gh issue view ${found.path} --json title,body,comments\` (do not rely only on the excerpt below). Call it ticket ${found.issue}.`
    : "Read that SPEC file in full from disk (do not rely only on the excerpt below).";
  const specTail = [
    "",
    "SPEC ref:",
    found.path,
    "",
    "SPEC (first 12000 chars for orientation; re-read the source for full text):",
    found.text.slice(0, 12000),
  ];

  const tests = await host
    .agent(
      [
        `You are the test-writer agent. Before anything else, read the first of these that exists and follow it: ${root}/.grok/agents/test-writer.md, then ${HOST_TEST_WRITER}.`,
        `Work in the git checkout at \`${root}\`.`,
        `Task: write the failing tests for the locked spec at \`${found.path}\`.`,
        readSpecLine,
        "Commit on the current branch. When that branch is `main` or `master`, first create and switch to a branch named for the SPEC.",
        "A different agent writes the production code after your commit is sealed.",
        ...specTail,
      ].join("\n"),
      { label: "Test/test-writer" },
    )
    .wait();

  if (tests.status !== "completed") {
    return [`## Test writer failed (${tests.status})`, `SPEC: ${found.path}`, tests.text || "no reason given", "", "No production code was changed."].join("\n");
  }

  const seal = await sealTestCommit(root, base, toolkit);
  if (seal.error) {
    return ["## Test commit not sealed", `SPEC: ${found.path}`, seal.error, "", "No production code was changed.", "", "Test writer report:", tests.text].join("\n");
  }

  const prompt = [
    "Read /Users/paulpham157/.grok/skills/poteto-mode/SKILL.md before anything else. Then follow /poteto-mode for this task.",
    `Work in the git checkout at \`${root}\`.`,
    `Goal: implement and verify the locked spec at \`${found.path}\`.`,
    found.issue
      ? `${readSpecLine} The PR body gets \`Closes #${found.issue}\`. Speak the pull request as PR#<n>. Follow poteto-mode playbooks for feature (or the matching playbook).`
      : `${readSpecLine} Follow poteto-mode playbooks for feature (or the matching playbook).`,
    `A test-writer agent already committed the failing tests for this SPEC as ${seal.sha}, and that commit is sealed. Make those tests pass by editing production code. Every test path stays as that commit has it, and new test files are the test-writer's to add.`,
    "When a sealed test contradicts the SPEC or cannot run, stop editing and name the path and your reason in your final message. This run leaves sealed tests as they are.",
    "Do not re-grill or rewrite the SPEC unless a contradiction blocks progress; note blockers instead.",
    "Implement the smallest change that meets the SPEC. Verify against real runtime checks (tests, commands, or live surface).",
    "Do not use Matt /implement, ticket chopping, or /arena. Build with one agent; /swarm is only for parallel checks.",
    "Evidence: use the first of these that exists, <repo>/../orca-e2b-grok/docs/phase-sessions.md, then /Users/paulpham157/Downloads/softwaredecisionfabric/orca-e2b-grok/docs/phase-sessions.md. When one exists, keep the evidence folder as steps 3, 4 and 6 to 8 of its One session section say. Its steps 1, 2 and 5 are this workflow's. Opening the PR is the user's next step with /pr.",
    "When done, report: what changed, evidence of verification (commands + outcomes, and the evidence folder with each not shown row when you kept one), remaining gaps.",
    ...specTail,
  ].join("\n");

  const run = await host
    .agent(prompt, {
      label: "Poteto/execute",
    })
    .wait();

  const check = await checkSeal(root, seal, toolkit);
  const sealed = sealSection(seal, check);

  if (run.status !== "completed") {
    return [
      `## Poteto failed (${run.status})`,
      `SPEC: ${found.path}`,
      run.text || "no reason given",
      "",
      sealed,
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
        "Under ## Evidence, name the evidence folder and each not shown row when the agent report names them.",
        "Under ## Gaps, name each sealed test the agent report says is wrong, with its reason.",
        "This workflow already ran `test-seal.py check` after the agent finished. Its result is the Seal block below, and it is printed above your report. Leave the seal check out of ## Gaps and ## Next when that block says `Check: OK`. When it says FAILED, make putting the test path back the first item of ## Next.",
        sealed,
        "Agent report follows:",
        run.text,
      ].join("\n"),
      { label: "Report/summary", readonly: true },
    )
    .wait();

  if (report.status === "completed") return [sealed, "", report.text].join("\n");
  return [sealed, "", `## Done (raw)`, `SPEC: ${found.path}`, "", run.text].join("\n");
}
