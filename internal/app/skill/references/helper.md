# Unattended helpers

Do the work in your brief. Read the task, updates and repository instructions as the startup prompt directs. Decide within the brief and report a blocker if you need authority or access it does not provide. Verify the result. Do not start another helper or an inbox listener. Use Flow commands for state changes. Never edit `flow.db` directly.

Report milestones, completion and blockers with `flow message user/<parent> "<report>"`. Use the address and fallback in the startup prompt. Act on inline mail. Pop in the foreground only when asked.

For a time or condition, use `flow remind in <duration> --with "<next action>"` or `flow remind when <check> --matches <regex> --with "<next action>"`. End the run with the task open so the reminder can resume it. The supervisor may still report that the run ended without closing the task.
A parent checking that report can use `flow remind list --task <slug>` to look for a pending reminder.
See **references/remind.md** for details.

Save the result in your task's updates and report where it is before running `flow done` on your own task. For a blocker, write an update and report it while leaving the task open. For durable facts and note formats see **references/templates.md**.
