# Manage task labels

Use `flow list tags` before proposing a label. It shows active vocabulary
and usage counts on non-archived tasks. Reuse a suitable label and confirm
any label the user did not name. Tags are single strings normalized to
lowercase and trimmed. Use `key:value` for keyed labels and omit the
display-only `#` prefix.

Pass one `--tag` or `--remove-tag` per label. Adding a duplicate is
idempotent. Repeated list filters match all given tags.

`flow update task <slug> --clear-tags` removes all labels. Confirm the
scope if unclear before clearing or replacing. Use
`--clear-tags --tag <new>` to replace everything, and never combine
`--clear-tags` with `--remove-tag`.
