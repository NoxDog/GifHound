<p align="center">
  <img src="docs/img/icon-128.png" width="96" alt="GifHound icon">
</p>

<h1 align="center">GifHound</h1>

<p align="center">
  Your own tagged GIF library for Windows.<br>
  Save real copies · tag & search · straight into Discord · import Discord & Telegram
</p>

<p align="center">
  <a href="https://github.com/NoxDog/GifHound/releases/latest/download/GifHound.exe"><b>⬇ Download GifHound.exe</b></a> ·
  <a href="https://noxdog.github.io/GifHound/">Website</a> ·
  <a href="https://ko-fi.com/noxdog">☕ Support on Ko-fi</a>
</p>

<p align="center">
  <img src="docs/img/library.jpg" width="720" alt="GifHound library">
</p>

## Features
- **Your own copies:** every GIF is downloaded into the `library` folder next to GifHound.exe, so deleted messages,
  expired Discord links and dead Tenor pages can't take it away.
- **Add by link:** paste one or many links (Tenor, Giphy, Discord, Imgur, any `.gif`/`.mp4`, or a page showing a GIF),
  type a few tags, click **Save copies**.
- **Tags & search:** autocomplete, `-tag` to exclude, `"two words"`, `is:fav`, `is:untagged`, `is:video`.
  Suggested tags come from each GIF's link and file name. Right-click a tag to rename it everywhere.
- **Into Discord fast:**
  - **Enter** copies the file; press **Ctrl+V** in Discord.
  - Drag a GIF out of the window into a chat.
  - **Quick picker:** press **Ctrl+Alt+G** in any app, type, press **Enter**, and it's pasted.
  - MP4s become real looping GIFs on the way out and are shrunk to fit your upload limit (10 MB, 50 MB or Nitro).
- **Favourites & recently sent** one click away, with a gold star on every favourite.
- **Dead-link checker:** checks weekly where your GIFs came from and shows how many links have died since. Those are the GIFs GifHound rescued.
- **Import:**
  - **Discord:** drop your data package zip; favourites are listed first.
  - **Telegram saved GIFs:** log in once with your own API ID (guide built in).
  - **Telegram chats:** choose a Telegram Desktop JSON export folder.
- **Duplicate finder:** spots the same GIF saved twice, even re-encoded. Keep one; the tags merge.
- **Bulk tagging:** Ctrl/Shift+click to select many, then tag, untag or delete.
- **One-click backup** to a zip in the `backups` folder.
- **Updates itself**: Settings → Check for updates shows what's new and installs it in one click. Only GifHound.exe is replaced; your library is left alone.
- **A bit of fun**: GIFs pop out and glow under the mouse, gold stars burst when you favourite, bubbles splash when you copy. Each effect has its own switch in Settings, and so does the dead-link checker.

## Keys
| Key | Action |
|---|---|
| **Ctrl+Alt+G** (any app) | Quick picker (change it in Settings) |
| **Arrows** | Move through GIFs |
| **Enter** | Copy (in the picker: paste into the app you came from) |
| **F** | Favourite |
| **T** | Edit tags |
| **Esc** | Clear search / go back |
| Any letter | Jump to search |

## Everything in one folder
```
GifHound\
  GifHound.exe
  library\    your GIFs
  data\       tags database, settings, browser cache, temp files, deleted\ (deleted GIFs land here)
  tools\      ffmpeg.exe (one click in Settings)
  backups\    backup zips
```
GifHound writes nothing to AppData. Move or back up the whole folder whenever you like.

## Notes
- **First run:** Windows SmartScreen may warn about an unsigned app. Click **More info → Run anyway**.
- The quick picker hotkey works while GifHound is open (minimized is fine).
- Discord attachment links expire after about a day, so very old Discord favourites may already be gone when you import.
  Tenor and Giphy links usually still work.
- Telegram keeps your 200 most recent saved GIFs. Telegram Desktop exports don't include the saved-GIFs panel,
  so that one needs the API login. Your login and API hash stay in the `data` folder.

## Build from source
Requires Go 1.26+. You can cross-compile from any OS:
```sh
go install github.com/tc-hib/go-winres@latest
go-winres make --in winres/winres.json --arch amd64
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-H windowsgui -s -w" -o GifHound.exe .
```
Run the tests with `go test ./...`. For UI work on Linux or macOS, `GH_DIR=/tmp/gh GH_UI=ui/index.html go run .`
serves the interface at http://127.0.0.1:8767 with the Windows-only actions logged.

## Support
GifHound is free. If it rescued your favourite GIF, you can [buy me a coffee on Ko-fi](https://ko-fi.com/noxdog) ☕

---
## License
GifHound is free software, licensed under the [GNU General Public License v3.0 or later](LICENSE).
You can use, study, share and modify it. If you distribute a modified version, you must also release
its source code under the GPL. Third-party components and their licenses are listed in
[THIRD_PARTY_NOTICES](THIRD_PARTY_NOTICES).

---
Made by [NightHound Dev](https://nighthounddev.fyi)
