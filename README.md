# movcaster

[![Release](https://img.shields.io/github/v/release/juliocesar/movcaster?sort=semver)](https://github.com/juliocesar/movcaster/releases/latest)
[![Homebrew](https://img.shields.io/badge/brew-juliocesar%2Ftap%2Fmovcaster-orange?logo=homebrew)](https://github.com/juliocesar/homebrew-tap)
[![Release workflow](https://img.shields.io/github/actions/workflow/status/juliocesar/movcaster/release.yml?label=release)](https://github.com/juliocesar/movcaster/actions/workflows/release.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/juliocesar/movcaster.svg)](https://pkg.go.dev/github.com/juliocesar/movcaster)

Throw a movie from your laptop onto the TV from the comfort of your terminal. 📺

movcaster is a terminal-only (CLI + TUI) tool that streams local video to a TV
over wifi — DLNA/webOS (grown against an LG TV) and Google Cast (Chromecast
built-in / Google TV panels) — with **soft** *and* **burned-in** subtitle
support, including the bitmap subtitle tracks (VobSub/PGS/`dvd_subtitle`) that
go2tv just shrugs at. No browser, no app, no cables. One binary.

Binge-friendly, too: it [auto-plays the next episode](#next-episode-automatically)
in the folder when one ends, and casts a [playlist](#playlists) of files in order.

![movcaster casting an .mkv with burned-in subtitles, showing the TUI progress bar and controls](docs/screenshot.png)

## Install

**Homebrew** (macOS/Linux — pulls in `ffmpeg` for you):

```sh
brew install juliocesar/tap/movcaster
```

movcaster is distributed as a cask. To upgrade, refresh the tap first, then
upgrade — without `brew update` the tap metadata is stale and the upgrade is a
no-op (note: `brew update movcaster` is *not* a thing — `update` takes no package
name; use `upgrade` to bump a package):

```sh
brew update && brew upgrade --cask movcaster
```

**Go** (if you have the toolchain):

```sh
go install github.com/juliocesar/movcaster@latest
```

**Prebuilt binaries:** grab a tarball for your OS/arch from the
[releases page](https://github.com/juliocesar/movcaster/releases), unpack it, and
drop `movcaster` somewhere on your `PATH`.

**From source:**

```sh
git clone https://github.com/juliocesar/movcaster && cd movcaster
go build -o movcaster .
```

> **Heads up:** every method except Homebrew assumes `ffmpeg` and `ffprobe` are on
> your `PATH` already (`brew install ffmpeg`). movcaster shells out to them and will
> tell you politely if they're missing.

## Quick start

```sh
# Who's out there?
movcaster -l

# Cast it. Subtitles and codecs are figured out for you.
movcaster "Some Show S01E01.mkv"
```

That's the whole pitch: point it at a file, hit play, grab the popcorn. 🍿

## More examples

```sh
# Peek at what's inside (and what subtitle plan it'd pick) without casting:
movcaster --info "Movie (1080p BluRay x265).mkv"

# Pin a specific TV (handy if you own more than one):
movcaster -t 192.168.1.42 episode.mkv

# Bring your own subtitles:
movcaster --sub Movie.es.srt Movie.mkv

# The file has five subtitle tracks and you want track 3 (run --info to list them):
movcaster --sub-track 3 Movie.mkv

# Dual-audio release? English plays by default. Want the other one (see --info):
movcaster --audio-track 0 Movie.mkv

# Force the burned-in path (always works, even on the weirdest bitmap subs):
movcaster --burn Movie.mkv

# Silence, please — no subtitles at all:
movcaster --no-subs Movie.mkv

# Binge a season: when an episode ends, the next one in the folder auto-plays
# (press n to skip ahead, --no-next to turn it off):
movcaster "Hannibal S01E01.mkv"

# Got a specific lineup? List the files and play them top to bottom:
movcaster --playlist tonight.txt
```

The first device you cast to is remembered (in `config.json` under
`~/Library/Application Support/movcaster/` on macOS, `~/.config/movcaster/` on
Linux), so plain `movcaster <file>` keeps finding your TV, even after it reboots
and shuffles its DLNA port around. TVs of different families coexist: `-l` shows
which engine (dlna, googlecast) owns each device, and `-t googlecast:<ip>` pins
one explicitly. A TV that speaks both, like most Google TVs, is listed once,
under Google Cast, with the other noted as `(also: dlna)`. Use `-t dlna:<ip>` if
you ever want that path instead.

### On a Google TV

Run this once, with the TV on:

```sh
movcaster --probe-device
```

It plays a couple of minutes of short test clips on the TV to measure what it
can play directly, then saves the result for that TV. Until you do, movcaster
assumes only what every Chromecast plays, so MKV files, HEVC video and Dolby
audio get converted on the fly instead of streamed as they are. After the probe,
a TV that handles them (most recent Google TVs do) plays them untouched.
Audio the TV can't play is converted to AAC, keeping 5.1 when the probe showed
the TV plays 5.1.

### When the TV can't decode a file

TVs change their minds: a firmware update or a soundbar plugged in can make a
TV refuse audio it played last month. When the TV reports it can't decode what
movcaster sent, movcaster retries on its own from the same spot: first with the
audio converted to stereo, then with the video converted, then both. The control
panel says what's happening. The retry that works tells movcaster what the TV
refused, and it remembers that for 14 days, so the next file like it goes
straight to the working version. After 14 days it tries the original again, in
case the TV changed back. `--info` lists what's remembered, and
`--probe-device` clears it. This works on Google TVs today.

### TUI controls

Once it's playing you get a little control panel:

`space` play/pause · `←/→` seek 10s (hold to speed up) · `↑/↓` volume · `m` mute · `s` subtitles (then `←/→` to fix their timing) · `a` audio · `n` next episode · `p` previous episode · `q` quit

Holding `←/→` scrubs: the first second moves 10s per repeat, then each step
grows the longer you hold, up to 2 minutes per repeat. Let go and the next press
is back to 10s.

Press `s` to open a subtitle picker: it lists every embedded track, any sidecar
file, and **Off**. Pick one and movcaster re-points the TV at a freshly built
stream and resumes where you were (text tracks go soft, bitmap tracks burn in).

The picker opens on the track that's currently active and scrolls, which matters
for releases that ship dozens of languages: `↑/↓` move a row, `pgup/pgdn` a
screenful, `g`/`G` jump to the top and bottom, `enter` applies, `esc` cancels.

Press `a` for the same picker over the audio tracks (only when the file has more
than one). English is picked by default when there is an English track. Given
the raw file, the TV picks a track by itself, so files with several audio tracks
stream a copy-only remux carrying just the chosen one: no quality loss and barely
any CPU, but each seek rebuffers for a second or two instead of jumping instantly.

### Fixing out-of-sync subtitles

1. Press `s` to open the subtitle picker.
2. Press `←` if the subtitles show too late, or `→` if they show too early. Each
   press moves them 0.25s, and the picker shows the running total.
3. Stop pressing. A second later the TV rebuffers briefly and picks up where you
   were, with the new timing.
4. Press `enter` or `esc` to close the picker. The timing stays.

The timing survives seeking and switching audio. It goes back to zero when you
pick another subtitle track or start the file again. It works on text subtitles
(embedded text tracks and `.srt`/`.vtt` files), not on burned-in ones: for those
the picker doesn't show the `←/→ sync` hint.

## All the flags

```
movcaster -l                       list TVs on the LAN (with their engine)
movcaster <file>                   cast (auto subtitles + auto codec fallback)
movcaster <file> -t TARGET         target a device (IP, IP:port, engine:host, or device URL)
movcaster <file> --engine NAME     restrict to one engine (dlna, googlecast)
movcaster <file> --info            print streams + the chosen subtitle strategy
movcaster --probe-device [-t T]    measure what a device actually plays, and save it
movcaster <file> --sub foo.srt     force an explicit soft subtitle
movcaster <file> --sub-track N     pick embedded subtitle track N (see --info)
movcaster <file> --audio-track N   pick audio track N (default: English if present)
movcaster <file> --burn            burn the selected subtitle into the video
movcaster <file> --soft            force soft subs (errors on bitmap tracks)
movcaster <file> --mux-soft        remux a bitmap track as soft (experimental)
movcaster <file> --no-subs         cast without subtitles
movcaster <file> --transcode       force a codec-compatibility transcode
movcaster <file> --no-next         don't auto-play the next episode when one ends
movcaster --resume                 continue the last played video
movcaster --resume-last PATTERN    continue the last played video matching PATTERN
movcaster --playlist list.txt      cast each file in a playlist, in order
```

## How subtitles are chosen

movcaster picks a strategy so you don't have to:

1. A sidecar `.srt`/`.vtt` (or `--sub`) → **soft** subs in the format the TV
   renders (SRT via `sec:CaptionInfoEx` on webOS, WebVTT tracks on Cast). The TV
   draws them; size/style live in the TV's caption settings.
2. An embedded **text** track → extracted → **soft**, same per-TV format
   (forced-only tracks are skipped when picking the default, since they subtitle
   just foreign-dialogue scenes).
3. A **bitmap** track (`dvd_subtitle`/PGS/VobSub) → **burned in** on the fly with
   ffmpeg `overlay` (playback starts in seconds; no full pre-encode).
   `--mux-soft` instead remuxes it as a soft track to try the TV's own renderer.

Curious what it'll do? `movcaster <file> --info` shows the decision without casting.

## Resume where you left off

Stop a movie partway and movcaster remembers. Next time you open the same file it
picks up right where you stopped — no fiddling with the seek bar. Positions are
saved per file (by absolute path) in `~/.movcaster/playback_index` when playback
stops or you quit. Finished something? It's cleared automatically, so a rewatch
starts from the top.

Don't remember which file you had on? `movcaster --resume` (no file argument)
picks the most recently played video and continues it. If that file has since
been deleted, it continues with the next episode still in the folder, and errors
if there's none. From there it behaves like a normal
cast, auto-advancing to the next episode on end unless you pass `--no-next`.

Juggling a few shows at once? `movcaster --resume-last PATTERN` continues the most
recently played video whose name matches `PATTERN` instead of just the very last
one. The match is fuzzy, not a regex — `movcaster --resume-last hannibal` finds
`Hannibal S02E10 - Naka-Choko.mkv`. Case, punctuation, and word order don't
matter, and a small typo is forgiven; an unrelated pattern that matches nothing
closely just errors rather than casting something random. Deleted files are
handled the same way as with `--resume`.

## Next episode, automatically

Casting a TV episode? When it ends, movcaster looks in the same folder for the
next episode of the same show and casts it — so a season just keeps playing.
It reads the season/episode out of the filenames (`Hannibal S01E01.mkv` →
`Hannibal S01E02.mkv`, tolerating different spacing and casing) and only advances
within the same show, so it never wanders off into an unrelated movie sitting in
the same folder. Press `n` to jump to the next episode early (`p` goes back one), or pass `--no-next`
to switch the whole thing off. A standalone movie with no episode number simply
plays and stops.

## Playlists

Have a specific lineup in mind? Drop the paths in a text file, one per line, and
cast the lot:

```
movcaster --playlist tonight.txt
```

```text
# tonight.txt — blank lines and # comments are ignored
/Volumes/media/Hannibal/S01E01.mkv
/Volumes/media/Hannibal/S01E02.mkv
shorts/interlude.mp4          # relative paths resolve from where you run movcaster
```

It plays them top to bottom; `n` skips to the next entry, `p` goes back one, `q` stops. Absolute
paths are used as-is, relative paths resolve against the current directory, and a
line pointing at a file that isn't there is skipped with a warning rather than
derailing the rest of the list. (Directory auto-advance is off in playlist mode —
the list is the running order.)

## Seeking

Direct-play files seek natively via HTTP byte ranges. During a transcode (burn-in,
codec fallback, or a container remux for Cast) the stream isn't byte-seekable, so a
seek restarts ffmpeg at the new offset (`-ss`) and re-points the TV at the fresh
stream. A remux copies both streams, so those restarts are fast. You scrub; it copes.

## Layout

All the orchestration lives behind `internal/core`, so the CLI is a thin client —
and a future HTTP/GUI front-end would be too.

```
main.go                  thin CLI: parse flags -> core.CastRequest -> render + drive TUI
internal/core            the reusable API: plan a cast, start it, control it, tear it down
internal/engine          the TV contract: Engine/Device/Session/Profile + registry
internal/engine/dlna     the DLNA/webOS engine (SSDP, AVTransport, DIDL, quirks)
internal/engine/googlecast  the Google Cast engine (mDNS, CASTV2 over TLS)
internal/engine/all      registers every engine (a new TV family = one line here)
internal/engine/enginetest  conformance suite + the no-cross-import architecture test
internal/mediaserver     local HTTP server (direct-play range + transcode pipe, CORS)
internal/probe           ffprobe wrapper + subtitle classification
internal/subs            subtitle strategy + extract/burn/remux ffmpeg args
internal/transcode       codec-compatibility transcode args
internal/tui             bubbletea view layer
internal/config          remembers the last device and per-device profiles
internal/resume          remembers playback position per file (~/.movcaster)
internal/nextep          finds the next episode in the directory (auto-advance)
internal/playlist        parses a playlist file (one video path per line)
```
