# Agent Instructions

1. Do not add, change, hide or delete anything in the Photos app without the user's consent.
2. Do not add or remove X bookmarks without the user's consent. This includes test runs of `refs` without `--keep-bookmarks`.
3. Trace every change you make to Photos or X bookmarks, also an accidental change. Write the traces to `traces/` in this repository. For each item, record the time, the action, the post links, the file name and the Photos ID, so the user can find and clean up the item. For test runs, use `--trace traces/<run-name>`. `traces/` is in `.gitignore`. Never commit traces, because they show the user's personal bookmarks.
4. `refs` must not read or write files outside this repository, except Photos and the user's `--save-to` folder. Its working files go to `.tmp/` (git-ignored) and are deleted after the run. Do not add config, state, history or cache files, except opt-in output such as `--trace`. Agents also keep their own scratch files and traces in this repository, git-ignored.
