# xart-importer

A personal tool to save art references from my X bookmarks to the Photos app.

`refs` reads my X bookmarks in the Helium browser, where I am signed in. It shows the posts with media on a web page in the local network, so I can open it on my iPad or phone. I pick the images and videos I want. `refs` downloads them at original quality, adds them to Photos, and removes their posts from my bookmarks.

## Requirements

- [Helium](https://helium.computer) with x.com signed in.
- macOS for the Photos import. On Linux and Windows, `refs` saves the files to a folder (`--save-to`).

## Setup

Clone the repo and use the build for your system from `dist/`:

| System | Binary |
|---|---|
| macOS, Apple silicon | `dist/refs-darwin-arm64` |
| macOS, Intel | `dist/refs-darwin-amd64` |
| Linux | `dist/refs-linux-amd64`, `dist/refs-linux-arm64` |
| Windows | `dist/refs-windows-amd64.exe` |

On the first run on macOS:

- The terminal app asks for access to Photos one time.
- The firewall can ask to allow incoming connections. Allow them, so other devices can open the picker.

To build from source, run `./build.sh` (Go, plus Xcode command line tools for the macOS Photos helper).

## Run

```sh
./dist/refs-darwin-arm64 --trace traces
```

- The first run shows all bookmarks with media. After a save, `refs` records the IDs of the shown bookmarks in `traces/seen.txt`. The next run reads bookmarks only until it reaches a recorded one, so it shows only the bookmarks you added since. If you quit without saving, nothing is recorded.
- Without `--trace`, each run shows all bookmarks.
- `refs` uses the X account that is active in Helium. To use another account that is signed in to Helium, add `--user <username>`. `refs` then switches Helium to that account, as the X account menu does, and Helium stays on it after the run. Use a different `--trace` folder for each account, because `seen.txt` is per folder.
- If Helium does not run, `refs` starts it in the background with remote debugging (macOS only). If Helium already runs without remote debugging, quit it first. On Linux and Windows, start Helium with `--remote-debugging-port=9222` yourself.
- `refs` opens x.com in a hidden tab, so you do not see it.
- When `refs` is ready, it prints the picker URLs.

## Use

1. Open a printed URL, such as `http://192.168.0.172:8765`, on a device in the same Wi-Fi, or through Tailscale.
2. Tap the media you want. **All** selects all media of a post, including the quoted post.
3. Tap the Save button. The page shows the progress. `refs` stops when it is done.

A post is removed from bookmarks if you pick at least one of its media. Posts with no picks stay bookmarked.

## Options

| Flag | Default | Description |
|---|---|---|
| `--port` | `8765` | Port of the picker page |
| `--user` | | X username to use. If another signed-in account is active, `refs` switches Helium to this one |
| `--cdp-port` | `9222` | Helium remote debugging port |
| `--save-to` | | Save files to this folder instead of Photos |
| `--keep-bookmarks` | `false` | Do not remove bookmarks after saving |
| `--trace` | | Write a record of each saved item (post links, file name, Photos ID) and the IDs of the shown bookmarks to this folder. Later runs with the same folder show only new bookmarks |

## Privacy

`refs` writes files only inside this repository. During a save, it downloads to `.tmp/` (git-ignored) and deletes it after the run, also when the save fails. It writes no config, state, history or cache files anywhere. After a run, your references are only in Photos (or in the `--save-to` folder). The only exception is `--trace`, which you must turn on yourself.

If a bookmark removal fails, `refs` prints the post link. Remove that bookmark by hand.
