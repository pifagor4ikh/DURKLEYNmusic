# DURKLEYNmusic

A music search bot. On Discord it joins the voice channel and plays the track. On Telegram it sends the track as a file.

Stack: Go, disgo with dave-go, go-telegram/bot, kkdai/youtube, FFmpeg. Do not switch the stack without the user's approval.

The bot runs on a server, so low memory use is the top priority: stream audio instead of loading whole files and limit parallel downloads. YouTube rate-limits frequent requests: cache tracks, queue downloads and back off instead of retrying.

## Code

- `main.go`: startup and `.env`. `internal/commands`: command catalog and shared replies. `internal/info`: admin access and process statistics.
- `internal/discord`: voice and per-server queues. `internal/telegram`: search, playlists, uploads and `file_id` reuse.
- `internal/music`: source selection, limits, external tools and disk cache. `internal/youtube`: YouTube clients and ranged downloads. `internal/webm` and `internal/player`: Opus packets and playback.
- Do not use `GetStream` from kkdai/youtube: it buffers the whole track in memory.
- Encryption uses dave-go, so the build needs no CGO. libdave is the fallback.
- Before committing run `gofmt -l .`, `go vet ./...` and `go test ./...`.

## Attribution

- Never add AI attribution: no `Co-Authored-By` trailers, "Generated with" lines, model names, badges or signatures. This covers commits, pull requests, issues, code, docs and releases.
- Do not list AI as an author, contributor, reviewer or maintainer.
- Keep the configured Git identity.
- Keep third-party licenses and copyright notices. Check `THIRD_PARTY_NOTICES.txt` when dependencies change.

## Writing

- Write everything in Russian: docs, commits, issues, pull requests and bot messages. Exceptions: this file and the license text.
- Keep it short and plain. No filler, marketing or restating the obvious.
- Do not describe planned features as working.
- Pull request description: one to three sentences on what changed and why. Mention what was not tested if it matters.

## Temporary files

- Put all temporary files in `.tmp/` at the project root: test builds, downloads, logs, cloned repositories. Create it if missing.
- Do not use the system temp folder or leave such files anywhere else in the project.
- Never commit `.tmp/`.

## Git

- Use only GitHub CLI (`gh`, including `gh api`) for GitHub operations. Use Git for version control and branch transfers.
- Work in a branch and merge into `main` through a pull request. Never force push.
- Never commit tokens, cookies, `.env` files or downloaded music.
