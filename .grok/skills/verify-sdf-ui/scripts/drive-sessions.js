const base = "__BASE__";
const page = await browser.open(base + "/#/sessions");
const first = await page.waitForText("Showing 1\u201320 of 25.");
if (!first.matched) {
  const text = await page.read();
  throw new Error("missing first page count: " + text.slice(0, 500));
}
const review = await page.waitForText("Recall review");
if (!review.matched) throw new Error("missing Recall review");
const statement = await page.waitForText("Use WAL mode for the store.");
if (!statement.matched) throw new Error("missing decision statement");
const pending = await page.grep("Keep the older label pending");
const offTurn = await page.grep("older turn that must stay off this page");
await page.screenshot({ format: "png" });
const snap = await page.snapshot({ mode: "interactive" });
function refNamed(snapshotText, name) {
  const lines = snapshotText.split("\n");
  for (const line of lines) {
    if (line.includes("[ref=") && line.includes(name)) {
      const match = line.match(/\[ref=(e\d+)\]/);
      if (match) return match[1];
    }
  }
  return null;
}
const nextRef = refNamed(snap.text, "Next");
if (!nextRef) throw new Error("no Next button");
await page.click(nextRef);
const second = await page.waitForText("Showing 21\u201325 of 25.");
if (!second.matched) throw new Error("missing second page count");
const offSession = await page.waitForText("sess-04");
if (!offSession.matched) throw new Error("sess-04 not on the next page");
await page.screenshot({ format: "png" });
const back = await page.snapshot({ mode: "interactive" });
const prevRef = refNamed(back.text, "Previous");
if (!prevRef) throw new Error("no Previous button");
await page.click(prevRef);
const returned = await page.waitForText("Showing 1\u201320 of 25.");
if (!returned.matched) throw new Error("did not return to the first page");
await page.waitForText("Use WAL mode for the store.");
const beforeSaveSnap = await page.snapshot({ mode: "interactive" });
await page.screenshot({ format: "png" });
const acceptRef = refNamed(beforeSaveSnap.text, "accept");
if (!acceptRef) throw new Error("no accept button");
await page.click(acceptRef);
const saved = await page.waitForText("review accept");
if (!saved.matched) throw new Error("choice did not show review accept");
const stillPending = await page.waitForText("Leave this label pending.");
if (!stillPending.matched) throw new Error("unset label disappeared");
await page.screenshot({ format: "png" });
await page.close();
return {
  pageId: page.id,
  offPageLabelBefore: pending,
  offPageTurnBefore: offTurn,
};
