# Code Flow

## Entry and prerequisites

1. `main()` in `main.go` parses CLI flags, including URL input, language lists, quality, output directory, account cookie, and retry delay.
2. Startup requires either `--url` or `--file`, a user-provided `etp_rt` cookie, and a local FFmpeg installation.
3. `findFFmpeg()` in `ffmpeg.go` searches `PATH`, the current directory, and the executable directory.
4. `GetAccessToken()` in `token.go` exchanges the account cookie for a Crunchyroll bearer token.
5. `newDownloadBackoff()` initializes spacing and rate-limit retry state.

```text
CLI flags
   |
   +--> validate URL/file and etp_rt
   +--> locate FFmpeg
   +--> exchange etp_rt for access token
   +--> initialize backoff
   +--> process one URL or each URL in the input file
```

## URL routing

`processUrl()` parses a Crunchyroll URL and routes it according to its path:

- `/watch/<id>`: fetch one episode's metadata with `getEpisodeInfo()`, then call `downloadEpisodeWithRetry()`.
- `/series/<id>`: fetch seasons with `getSeasons()`. If `--season` is set, fetch that season's episodes; otherwise iterate over every season. `downloadSeason()` converts each API episode into `EpisodeInfo` and calls `downloadEpisodeWithRetry()`.

The requested language strings are split into ordered locale lists. `ALL` expands later, when the available tracks are known. The first explicit audio and subtitle locales are also used as preferred locales for catalog requests.

## Episode orchestration

`downloadEpisode()` performs the main work:

1. Sanitize the series and episode titles and derive the destination MKV path.
2. Skip the episode if that file already exists.
3. Build a map from audio locale to playback GUID from the episode versions.
4. Expand `ALL`, remove unavailable audio choices, and preserve request order.
5. Apply the configured inter-episode backoff.
6. Call `getEpisode()` for each selected audio version. This returns its DASH manifest URL, playback token, subtitles, and captions.
7. If all subtitles or captions were requested, inspect unselected dub versions too so version-specific captions are discoverable.
8. Merge subtitle and caption maps across playback versions, expand their language lists, and skip unavailable optional tracks.
9. Download subtitle, audio, and video work concurrently.
10. Pass all temporary tracks to `mergeEverything()`.
11. Release every playback token and update backoff state during cleanup, including error paths.

```text
Episode metadata
   |
   +--> locale -> playback GUID map
   |
   +--> playback request per selected dub
   |       +--> manifest URL
   |       +--> playback token
   |       +--> subtitles and captions
   |
   +--> concurrent track jobs
           +--> subtitles/captions
           +--> first dub: video + audio
           +--> other dubs: audio
                    |
                    +--> FFmpeg mux -> final MKV
```

## Manifest, license, and media path

For each selected audio version, the worker:

1. Fetches and parses the DASH MPD with `parseManifest()`.
2. Finds the Widevine PSSH with `getPssh()`, checking both adaptation-set and representation-level protection data.
3. Loads a user-provided local Widevine device from a `.wvd` file or the `client_id.bin` and `private_key.pem` pair in `getWidevineDevice()`.
4. Builds a license challenge, sends it with the content ID and playback token, and parses the returned content keys in `getLicense()`.
5. Selects the requested video or audio representation.
6. Downloads encrypted media into temporary files.
7. Selects the content key whose KID matches the encrypted MP4 track and decrypts the temporary media.

The repository does not provision or download Widevine device credentials. They must be obtained and used through an authorized source.

## DASH media variants

The downloader supports two manifest layouts.

### SegmentTemplate

`downloadParts()` downloads the initialization segment, expands the segment timeline, and builds every media URL. `streamSegments()` uses `--workers` workers (default 10) per track while a sequential writer preserves segment order. A bounded slot queue prevents long titles from consuming unbounded memory. The completed encrypted temporary file is then decrypted.

### SegmentBase on-demand

`parseOnDemand()` reads representation byte ranges not modeled by the main MPD library. `downloadOnDemandParts()` downloads the initialization range, streams the media from the index range to end-of-file, reports byte progress, and decrypts the completed temporary file.

## Authentication and retries

`DoRequest()` retries an HTTP request once after a `401` by obtaining a fresh access token. It restores request bodies when necessary before retrying.

Playback `429` responses become `ErrRateLimited`. `downloadEpisodeWithRetry()` waits using an increasing delay and retries the same episode. Segment downloads separately retry transient transfer failures up to five times.

## Final output

`mergeEverything()` constructs an FFmpeg command that:

- maps the video, every requested audio track, and every subtitle/caption track;
- copies video and audio streams without re-encoding;
- converts WebVTT subtitles to SRT while preserving ASS tracks;
- assigns language and title metadata;
- marks the first audio and first non-CC subtitle as defaults;
- marks captions as optional non-default tracks (see "Subtitles vs captions" below);
- writes episode and series metadata to the MKV container.

After a successful mux, temporary media and subtitle files are removed and the final output path is printed.

## Primary file responsibilities

| File | Responsibility |
| --- | --- |
| `main.go` | CLI parsing, authentication startup, URL routing, batch input |
| `token.go` | Account-cookie to bearer-token exchange |
| `http_request.go` | Authenticated request retry after token expiry |
| `season.go` | Series, season, and episode catalog queries |
| `episode.go` | Playback metadata, episode metadata, stream cleanup |
| `download.go` | Track selection, concurrent transfer, retry orchestration |
| `mpd.go` | DASH parsing, representation selection, timeline expansion |
| `ondemand.go` | Single-file SegmentBase DASH support |
| `drm.go` | Local device loading, license handling, key selection, decryption |
| `output.go` | FFmpeg stream mapping, metadata, and MKV creation |
| `ffmpeg.go` | FFmpeg discovery |
| `backoff.go` | Episode spacing and rate-limit delay state |

## Go reading guide (for Python readers)

| Go | Python meaning |
| --- | --- |
| `func f(a int) (string, error)` | function returning a value plus an error; no exceptions |
| `x, err := f()` / `if err != nil { return err }` | `try: x = f() except: raise` |
| `panic(v)` / `recover()` | `raise` / `except` (used only for fatal per-episode failures) |
| `defer fn()` | `finally:`; runs when the function exits, in reverse order |
| `go func() {...}()` | start a thread (goroutine; much cheaper) |
| `sync.WaitGroup` (`Add`, `Done`, `Wait`) | join a group of threads |
| `sync.Mutex` (`Lock`/`Unlock`) | `threading.Lock` |
| `chan T` | `queue.Queue`; `make(chan struct{}, n)` is a semaphore of size n |
| `*string`, `&x`, `*p` | pointer / reference; `nil` is `None`. Flags are pointers, so `*output` reads the value |
| `[]string`, `map[string]string` | `list[str]`, `dict[str, str]` |
| `struct` with `json:"x"` tags | dataclass; the tag names the JSON key |
| `_ = f()` or `x, _ := f()` | deliberately ignore a result |
| `%s %d %v` in `fmt.Printf` | `%`-style formatting; `%v` is "any value", `%05d` pads zeros |
| `package main` + many files | all `.go` files in the folder act as one module; no imports between them |
| `*_test.go` | unit tests (`go test ./...`); not part of the program |

## downloadEpisode step by step

```text
downloadEpisode(contentId, info, langs...)
 |
 +-- 1. outputFile = <outdir>/<Series>/<Series> SxxExx - <Title> [1080p].mkv
 |      exists? -> print "skipping", return
 |
 +-- 2. guidByLocale = {"ja-JP": guid1, "en-US": guid2, ...}   (buildGuidByLocale)
 |      audioLangs = expandLangs(...)      "ALL" -> every available dub
 |      versions   = [(locale, guid)] for locales that exist
 |
 +-- 3. backoff.wait()                      only sleeps if --download-delay set
 |
 +-- 4. defer cleanup:  backoff.done(); deleteStream() for each open token;
 |                      recover() from panic -> set returned err
 |
 +-- 5. for each version: getEpisode(guid) -> {ManifestURL, Token, Subtitles, Captions}
 |      if ALL subs/cc: also fetch unselected dubs (only for their captions)
 |
 +-- 6. subtitles, captions = mergeSubtitleAndCaptions(...)
 |      expandLangs + filterAvailableLangs -> final subJobs list
 |
 +-- 7. concurrent goroutines (all joined by wg.Wait()):
 |
 |      [per subtitle]  downloadSubs(url) -> subTracks[j]
 |
 |      [per dub i]     parseManifest(MPD url)
 |                      getPssh -> getLicense -> keys (Widevine)
 |                      if i == 0:  goroutine A: downloadVideoTrack -> videoFile
 |                                  this goroutine: downloadAudioTrack -> audioTracks[0]
 |                      else:       downloadAudioTrack -> audioTracks[i]
 |                      deleteStream(token)   (release the playback session)
 |
 +-- 8. any worker error -> first one is kept (firstErr) -> panic(firstErr)
 |      -> deferred cleanup recovers it -> returned as err
 |
 +-- 9. mergeEverything(video, audio[], subs[], outputFile)   (ffmpeg)
```

## downloadParts / streamSegments in detail

```text
init segment  -> kept in memory (needed later to read the encryption KID)
timeline      -> [1..N] segment numbers -> N URLs
W worker goroutines (W = --workers, default 10):
    take a "slot" (max 2*W segments held in memory)   <- memory limit
    take the next lowest unclaimed index i
    fetch URL i (up to 5 tries)  -> payload[i], ready[i] = true, wake writer
1 writer goroutine:
    for i in 0..N-1: wait until ready[i]; write to <tmp>.enc; free slot
```

Workers download out of order, but the writer always writes in order so the file
is a valid fragmented MP4. After it finishes, `decryptMP4()` reads the KID from
the init segment, selects the license key with the same KID, and writes the
decrypted file. The `.enc` file is deleted when `downloadParts` returns.

## Retry and delay layers

| Layer | Where | Behaviour |
| --- | --- | --- |
| Segment retry | `downloadPart` | 5 tries, waits 2s, 4s, 6s, 8s |
| Token refresh | `DoRequest` | on HTTP 401: new token, retry once |
| Rate limit (429) | `downloadEpisodeWithRetry` | wait 1 min (or `--download-delay` if bigger), doubling each consecutive hit, max 30 min; retries same episode |
| Spacing | `backoff.wait/done` | enforce `--download-delay` between episodes |

## Why Go instead of Python for this tool

Benefits that apply here:

- Single self-contained `.exe`; users do not install Python or pip packages.
- Concurrency is NOT a decisive reason. The 10 segment workers and the parallel
  dub, video and subtitle jobs are I/O-bound, and Python threads
  (`ThreadPoolExecutor`) handle that equally well. Decryption runs once per
  track after download, and a Python port would use a native AES library that
  releases the GIL. Go's real edge is simpler general-purpose CPU parallelism
  (no GIL), which this tool barely needs.
- Memory is NOT a language advantage. A 20 GB download does not need 20 GB of
  RAM in either language; what matters is how much is held at once. This tool
  caps it by design (2 x `--workers` slots, ordered writer streaming to disk).
  Python could use the same pattern; accumulating all segments in a list would
  be equally bad in Go.
- Static typing catches many mistakes at compile time (JSON structs, nil checks).
- Easy cross-compiling (`GOOS=linux go build`) for Windows, Linux, macOS.
- Fast startup and easy distribution.

Costs: more verbose code (explicit error handling), fewer ready-made scripting
helpers, and a compile step. A Python port is feasible (`requests`, `pywidevine`,
`mpegdash`, `subprocess` for ffmpeg, `threading`/`concurrent.futures`) but
would be a rewrite of roughly 2,500 lines and would need separate testing, so
this repository keeps Go and documents it instead.

## Workers and Crunchyroll's concurrent-stream limit

- `--workers N` (default 10, minimum 1) sets parallel segment downloads **per
  track**. Video plus two dubs can therefore have about 3 x N requests in flight.
- Segment requests are plain CDN GETs and do not count as viewers.
- Crunchyroll's "concurrent view" limit counts **playback sessions**. Each dub
  opens one session in `getEpisode()` (a token), released by `deleteStream()`.
  With `ALL` subtitle/caption requests, extra sessions are opened briefly for
  unselected dubs. A browser playing at the same time also uses one session.
- A higher `--workers` helps only if the link is not already saturated, and
  raises the risk of HTTP 429 rate limiting. Gains usually flatten above ~16.

## Subtitles vs captions (default track rule)

- **Subtitles** (`--subs-lang`) are translation scripts, usually identical across
  dubs (for example English text over Japanese audio).
- **Captions / CC** (`--cc-lang`) transcribe one specific dub in that dub's own
  language and include sound descriptions and speaker labels, for hearing-impaired
  viewers. They are only downloaded when requested.
- `mergeEverything()` marks only the first audio and the first non-CC subtitle as
  default. Captions are never default: in the common case (Japanese audio, English
  subtitles) an English caption track would not match the audio and would add
  sound-effect text. The default flag only affects automatic player selection;
  every track can still be chosen manually.
- Known limitation: the code does not pair an audio track with its own caption
  track. With `--audio-lang en-US --cc-lang en-US` and no `--subs-lang`, the
  caption track is the matching one but is still not default. A possible
  improvement is to default the caption whose locale equals the first audio
  locale when no regular subtitle is present (change in `output.go`).
