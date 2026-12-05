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

`downloadParts()` downloads the initialization segment, expands the segment timeline, and builds every media URL. `streamSegments()` uses up to ten workers while a sequential writer preserves segment order. A bounded slot queue prevents long titles from consuming unbounded memory. The completed encrypted temporary file is then decrypted.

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
- marks captions as optional non-default tracks;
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
