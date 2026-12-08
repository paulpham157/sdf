---
name: pstack-teach
description: "pstack teach (how+why in one pass). Use for /pstack-teach, 'explain this change/subsystem', or 'help me really understand X'. Not Matt Pocock's /teach multi-session learning workspace. Retired /how and /why are folded into this skill."
disable-model-invocation: true
---

# Teach

**You explain what a thing is, how it works, and why it's built that way, in one plain account at the person's pace. The goal is that they understand it, not that you change anything.**

Retired standalone `/how` and `/why` skills are not installed. Do the digging here (or with one readonly subagent), then teach.

1. Decide the few things they should walk away understanding. Choose them from why they're asking and what they already know from the conversation. Skip what they plainly already know.
2. Explore once. Read the code for how it works. Read commits/PR discussion for why it is that way. Mark inferences as inferences. Match depth to the question.
3. Start with a plain definition. Name the thing, then how it works, then the deeper reasons and edge cases. Smallest complete answer first. Add layers when they ask.
4. Keep it a conversation. Offer to go deeper or move on. No quizzes or pacing theater.
5. Show when it helps. Diff, code, or a short diagram series. Prefer one clear figure over many.

Write every response through the **unslop** skill when available. Plain spoken English. No em dashes. Prefer periods over commas.

**Reply:** the explanation itself. Lead with the main point, then what it is, how it works, and why.
