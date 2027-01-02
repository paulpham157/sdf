const base = "__BASE__";
const token = "__TOKEN__";
const tab = await context.newPage();
const seen = (text) => tab.getByText(text).first().waitFor({ timeout: 15000 });
const count = (text) => tab.getByText(text).count();
const shots = {};
const shot = async (name) => { shots[name] = await tab.screenshot({ type: "png" }); };

await tab.goto(base + "/#/sessions");
await tab.getByLabel("Access token").fill(token);
await tab.getByRole("button", { name: "Sign in" }).click();
await tab.getByLabel("Access token").waitFor({ state: "detached" });
await tab.goto(base + "/#/sessions");

await seen("Showing 1–20 of 25.");
await seen("Recall review");
await seen("Use WAL mode for the store.");
const offPageLabelBefore = await count("Keep the older label pending");
const offPageTurnBefore = await count("older turn that must stay off this page");
if (offPageLabelBefore || offPageTurnBefore) throw new Error("off-page content on the first page");
await shot("01-before-next");

await tab.getByRole("button", { name: "Next" }).click();
await seen("Showing 21–25 of 25.");
await seen("sess-04");
await shot("02-after-next");

await tab.getByRole("button", { name: "Previous" }).click();
await seen("Showing 1–20 of 25.");
await seen("Use WAL mode for the store.");
const accept = tab.getByRole("button", { name: "accept" }).first();
await accept.scrollIntoViewIfNeeded();
await shot("03-before-save");
await accept.click();
await seen("review accept");
await seen("Leave this label pending.");
await shot("04-after-save");
await tab.close();
return { offPageLabelBefore, offPageTurnBefore, ...shots };
