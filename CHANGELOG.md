# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/),
and this project adheres to [Semantic Versioning](https://semver.org/).

## [Unreleased]

## [1.9.0] - 2026-12-14

### Added
- Statistics view (the Stats button, or the "Space saved" card): space saved and files processed over 30 days, 12 weeks or 12 months, savings by original codec, average reduction and encoding speed. The daily figures are kept when the queue history is cleared.

## [1.8.0] - 2026-12-14

### Added
- "Ignore window until" above the queue: start jobs outside the scheduled hours until the queue is finished, or until a chosen date and time. It survives restarts, and jobs already running when it ends are left to finish.

## [1.7.1] - 2026-12-14

### Fixed
- The queue prediction waits for the schedule window and names the day when it
  does not finish today

## [1.7.0] - 2026-12-14

### Added
- The queue shows how long it has left and when it should finish

### Changed
- The 1080p and 720p presets no longer skip smaller files that can still save
  space: anything not yet HEVC or AV1, and heavy HEVC or AV1. Nothing is upscaled

### Added
- Filters to show only what is not processed yet, or only what already is

### Fixed
- Clicking just left of a selection tick no longer opens the folder

## [1.6.1] - 2026-12-14

### Changed
- An OIDC session lasts 24 hours, like a password one, instead of expiring with
  the provider's ID token. Access removed at the provider takes up to 24 hours
  to reach an open session

### Fixed
- The page no longer reloads every few minutes, and after signing in again it
  returns to the folder that was open

## [1.6.0] - 2026-12-14

### Added
- Estimated saving per file and folder with the selected preset, and ordering by
  potential gain. Estimates learn from finished jobs
- "Analyze" encodes three short samples to measure the saving of a file

### Fixed
- Restarting Shrinkray or its container no longer cancels the running job: it
  goes back to the queue and starts again

## [1.5.2] - 2026-12-14

### Changed
- Larger click area for the selection ticks
- The selection is kept while moving between folders, with a count of what is
  selected elsewhere and a Clear link
- The Queued section folds like the others

### Fixed
- The resource bar no longer shifts as its numbers change
- Selecting a folder and a file inside it queues the file once
- Lowering "Concurrent jobs" no longer cancels running jobs: the extra ones
  finish first

## [1.5.1] - 2026-12-14

### Fixed
- When the session expires the page goes to the login screen instead of
  failing with HTTP 401

### Added
- "Keep Mark" turns an already processed file or folder into a manual mark, so
  it survives clearing the history. Marked files show a "Marked" tag

## [1.5.0] - 2026-12-14

### Fixed
- "Clear history" no longer removes "Mark Processed" marks, says how many files
  become selectable again, and stays cleared after a restart. Marks made before
  this version are stored with the history and are still cleared with it
- Processed records survive while their folder is unavailable

### Added
- A separate button removes manual marks
- Resource bar: CPU, memory, GPU, media and temp disk space and running jobs,
  each against what is available. Intel GPU usage counts only Shrinkray's encodes

## [1.4.1] - 2026-12-14

### Changed
- The 1080p and 720p presets fit the whole picture inside 1920x1080 or 1280x720:
  a 3840x1600 film becomes 1920x800 instead of 2592x1080. Nothing is cropped

## [1.4.0] - 2026-12-14

### Added
- Keep or remove audio and subtitle tracks by language (off by default).
  At least one audio track is always kept
- Logs view: the server log and one log per job, from the header and each job
- The file list marks the file or folder being encoded
- The queue has its own "Queued" section, above completed, skipped and failed

### Changed
- An output with no audio is rejected when the original had it

## [1.3.2] - 2026-12-14

### Fixed
- The 1080p and 720p presets skipped larger files that already used the target
  codec instead of downscaling them

## [1.3.1] - 2026-12-14

### Changed
- Clicking a folder opens it; its checkbox selects it

### Fixed
- With the overview panel showing, a long file list pushed the Start Transcode
  button off the screen
- File names are readable on narrow screens

## [1.3.0] - 2026-12-13

### Added
- The output is checked (readable, same duration) before the original is touched
- Overview panel: space saved, last activity, failures and kept originals
- Kept originals can be deleted automatically after a number of days
- Failures-only notification mode
- Notifications are sent by the server, even with the page closed, and stay on

### Fixed
- Folder and file names with quotes or markup no longer break the file browser or
  run as code
- The breadcrumb starts at the media folder instead of the filesystem root
- Security: paths in sibling folders that share the media folder's name prefix
  (such as `/media-private`) can no longer be browsed or transcoded
- A failed copy after transcoding no longer loses the original file
- Transcoding no longer overwrites an existing `.mkv` or `.old` file

### Security
- Fixed vulnerabilities in `go-jose` that were reachable through OIDC login
  (GO-2026-4945, GO-2026-6810, GO-2026-6812, GO-2026-6813).

### Changed
- Start Transcode asks for confirmation when originals will be deleted
- Building from source now requires Go 1.26 or newer. The Docker image is built
  with Go 1.26.12, and CI uses Go 1.26.
- Updated dependencies: `golang.org/x/crypto` 0.46.0 to 0.61.0,
  `golang.org/x/oauth2` 0.34.0 to 0.38.0, `github.com/coreos/go-oidc/v3` 3.17.0
  to 3.22.0, `github.com/fsnotify/fsnotify` 1.8.0 to 1.10.1, and the indirect
  `github.com/go-jose/go-jose/v4` 4.1.3 to 4.1.9 and `golang.org/x/sys` 0.39.0
  to 0.51.0.

## [1.2.0] - 2026-12-13

### Fixed
- VAAPI AV1/HEVC transcode failure with "Impossible to convert between the formats
  supported by the filter 'Parsed_null_0' and the filter 'auto_scale_0'" error.
  This is a common issue for Unraid users with Intel Arc (A380, A770, B580) or AMD
  RDNA GPUs using VAAPI hardware encoding. Root cause: FFmpeg auto-inserted software
  scaling filters when using VAAPI hardware decode, which cannot handle VAAPI memory
  surfaces. Fix adds explicit `-vf scale_vaapi=format=nv12` filter to keep frames
  on GPU and ensure proper NV12 colorspace conversion for Intel QuickSync/AMD hardware.
- VAAPI mid-encode failures (exit code 218) when transcoding 10-bit/HDR content.
  Added automatic bit depth detection and pixel format selection: uses `nv12` for
  8-bit content and `p010` for 10-bit/HDR content. This prevents format mismatch
  errors that previously caused transcodes to fail mid-stream.
- "Multiple -codec/-c/-acodec/-vcodec options specified for stream 0" warning when
  using VAAPI encoders. Changed stream mapping from `-map 0 -c:v copy -c:v:0 encoder`
  to explicit stream selectors (`-map 0:v:0 -map 0:v:1? -map 0:a? -map 0:s?`).
- Ensured `-qp` quality parameter is always set for VAAPI encoders to avoid
  "No quality level set; using default (25)" warning.

### Added
- Bit depth detection during file probing (8-bit, 10-bit, 12-bit)
- VAAPI health check diagnostics for troubleshooting GPU access issues
- Optional authentication (password login or OIDC) with logout, disabled by default
- ntfy notifications
- Optional tabbed layout with activity badges
- Dark mode and accessibility improvements
- Processed-file history and indicators, with exclusion from bulk transcodes
- Manual queue reordering, pause/resume, and Skipped and Failed sections
- Sorting, filtering, directory history and a video info modal in the file browser
- Optional software fallback (`allow_software_fallback`, default off)
- Config file watcher that reloads changes
- GPU device permissions set up automatically at container startup
- Playwright end-to-end tests

### Changed
- `LIBVA_DRIVER_NAME` is no longer forced to `iHD`; libva auto-detects the driver,
  so AMD GPUs are not pushed onto the Intel one
- Removed `intel-media-va-driver-non-free`; the `linuxserver/ffmpeg` base image
  already ships the Intel `iHD` driver
- `docker-compose.dev.yml` now builds the image and requires `/dev/dri`
- Docker image is built with Go 1.24
- Better performance with large queues (virtual scrolling, batched progress updates)
- Improved error messages for VAAPI failures with specific troubleshooting hints

## [1.1.0] - 2025-12-28

### Added
- Skip files already encoded in target codec (HEVC/AV1) to prevent unnecessary transcoding
- Skip files already at target resolution when using downscale presets (1080p/720p)
- Version number displayed in Settings panel

## [1.0.0] - 2025-12-25

### Added
- Initial public release
- Hardware-accelerated transcoding (VideoToolbox, NVENC, QSV, VAAPI)
- HEVC and AV1 compression presets
- 1080p and 720p downscale presets
- Batch folder selection for entire TV series
- Async job creation to prevent UI freezes
- Pushover notifications when queue completes
- Retry button for failed jobs
- Mobile-responsive stats bar
- Queue persistence across restarts
