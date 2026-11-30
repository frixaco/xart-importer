# Agent Instructions

1. Do not add, change, hide or delete anything in the Photos app without the user's consent.
2. Do not add or remove X bookmarks without the user's consent. This includes test runs of `refs` without `--keep-bookmarks`.
3. Trace every change you make to Photos or X bookmarks, also an accidental change. Write the traces to `traces/` in this repository. For each item, record the time, the action, the post links, the file name and the Photos ID, so the user can find and clean up the item. For test runs, use `--trace traces/<run-name>`. `traces/` is in `.gitignore`. Never commit traces, because they show the user's personal bookmarks.
4. Switching the X account changes the active account in all of Helium, not only in the hidden tab of `refs`. Do not switch accounts while a `refs` run is in progress, because its save removes bookmarks from the account that is active at that time. After a test switch, switch back to the account that was active before.
5. `refs` must not read or write files outside this repository, except Photos and the user's `--save-to` folder. Its working files go to `.tmp/` (git-ignored) and are deleted after the run. Do not add config, state, history or cache files, except opt-in output such as `--trace`. Agents also keep their own scratch files and traces in this repository, git-ignored.

## X account switching

`--user <username>` (in `x.go`, `useAccount`) works like this. It was tested in Helium with two signed-in accounts.

- The `twid` cookie (`u=<user ID>`, readable by page JS) holds the active account.
- `GET /i/api/1.1/account/multi/list.json` lists the signed-in accounts (`user_id`, `screen_name`). It uses the same headers as the Bookmarks request.
- `POST /i/api/1.1/account/multi/switch.json` with the form body `user_id=<ID>` makes that account active. It returns `200 {"status":"ok"}`. This is the call of X's account menu.
- After the switch, the page's `ct0` and `twid` cookies are not available until the next page load. So `refs` loads the bookmarks page again, takes the new request headers, and checks `twid`.
