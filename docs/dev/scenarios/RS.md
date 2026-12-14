## 15. rotate-state

**RS-1**
- Run manually at ≥ 100 KiB (or with `--force`), keeping 300 records. It keeps:
  - The header and open readies.
  - The newest blocked/paused entry (per lane).
  - Open queued lines and owner decisions of the last 7 days.
  - The highest spawn per prefix and the current run.
- The rest is archived to `state/archive/<p>-<date>.md`. Kept plus archived equals before.
- Source: `rotate-state.sh`. Test: `internal/render/render_test.go`. Mark: CHANGES (C-STORE).
  The rendered Markdown shows a window. The store keeps everything, with retention by policy.

**RS-2**
- Appends during the swap survive. A failure leaves the file byte for byte as it was.
- Test: `internal/render/render_test.go`. Mark: CHANGES.
  Rendering writes a temp file and renames it; it never edits in place.
