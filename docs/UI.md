# Muster UI

The visual system for the web UI and the phone app. Every screen is drawn on the design canvas: <https://claude.ai/artifact/J1ZjzqiQrF5w4Bcd3dq5W1>. Build from the canvas, and check new screens against the rules here before shipping them.

## 1. The method

These rules matter more than any exact color. If colors change, keep the logic.

1. **Every color has one job.** A hue means the same thing on every screen, and nothing else uses it.
2. **Neutral by default.** Surfaces, text and charts are grays. Color appears only where something needs attention or can be tapped.
3. **Contrast makes the structure.** A near-black page, lighter rounded sections on it, and lighter fills inside them. No borders or shadows are needed to separate regions.
4. **One geometry.** A fixed set of corner sizes, nested so inner corners are smaller than outer ones, and one spacing grid.
5. **One font family**, the platform's own, with tabular numbers. Monospace only for things compared character by character.
6. **Show, don't tell.** Charts, timelines and tags instead of sentences. Help goes behind a small (i) button.
7. **Native patterns per platform.** The app uses Android's navigation and sheets; it is not the website in a frame.

## 2. Color roles

Based on Apple's system palette. The orange is pushed toward red so it never reads as gold or mustard.

| Token | Dark | Light | Only means |
|---|---|---|---|
| `--accent` | `#0071e3` | `#0071e3` | The main action, and the selected destination in the app's navigation |
| `--link` | `#0a84ff` | `#0066cc` | Secondary actions and links (text on a gray pill) |
| `--ok` | `#30d158` | `#1f8a3c` | In policy, healthy, inside target |
| `--open` | `#48484a` | `#c7c7cc` | Open but not urgent (bars and chart fills) |
| `--soon` | `#ff8a3d` | `#c4520a` | Due within 72 hours |
| `--bad` | `#ff453a` | `#d70015` | Overdue, failed, rolled back, and buttons that can't be undone |
| `--unk` | `#8e8e93` | `#6c6c70` | No answer (always drawn dashed) |

Status tags pair each status color with a dark tint of it (`--ok-c`, `--soon-c`, `--bad-c`) as the fill and the full color as text. Open tags use the gray fill with secondary text.

**Neutrals (dark / light):** page `#000000` / `#f2f2f7`, section `#1c1c1e` / `#ffffff`, fill inside a section `#2c2c2e` / `#eeeef3`, selected thumb `#636366` / `#ffffff`, rule `#38383a` / `#e5e5ea`, text `#ffffff` / `#000000`, secondary text `#aeaeb2` / `#48484e`, tertiary text `#8e8e93` / `#6c6c70`.

All colors are CSS custom properties on the root, with a `[data-theme="light"]` block that only overrides them. Components never use color literals. The one exception is white text on the red button.

**Never:** gold, mustard or amber; gradients; glows; translucent selected states; colored side stripes on rows or cards; status colors used as decoration.

## 3. Geometry

| Element | Corner radius |
|---|---|
| Section (a rounded region on the page) | 16 px |
| Fill block inside a section (chart well, list inside a sheet) | 10 to 12 px |
| Segmented control track / thumb | 10 px / 8 px |
| Status tag, icon tile | 8 px |
| Bars in charts | half their height (rounded ends) |
| Buttons | fully rounded (pill) |
| App bottom sheet | 28 px on the top corners |

Spacing is on an 8 px grid: 24 px page padding and gaps between sections, 16 to 20 px inside a section, 32 px between rows of sections. Section titles sit above their section, outside it. Settings switches are iOS-style: green when on, gray when off, with any explanation behind an (i) button.

## 4. Type

- **Family:** the platform's own: `-apple-system, BlinkMacSystemFont, "SF Pro Text", "Segoe UI Variable Text", "Segoe UI", Roboto, sans-serif`. Tabular numbers everywhere.
- **Monospace:** `ui-monospace, "SF Mono", "Cascadia Mono", "Roboto Mono", monospace`, for versions, hashes, CVE IDs and formulas only. Hostnames are in the normal font, semibold.
- **Sizes:** 13 (labels, secondary), 15 (body), 17 (sub-section titles), 22 (section titles), 34 (page and app titles), 56 (the posture number). Weights 400 and 600.
- **Dates:** `Fri 11 Dec, 06:00` in the owner's time zone, 24-hour.

**No product name in the chrome.** The top bar holds only the navigation; the app's name lives only in the browser tab, never in the top-left corner or as a page heading. This applies to every screen and to the phone app.

## 5. Components

- **Section:** rounded region on the page color, title above it (22 px, semibold), optional legend or filter at the right of the title.
- **Segmented control:** the web navigation and in-page filters. Gray track, solid thumb on the selected item. No tinted selected states.
- **Status tag:** short label (`OK`, `Sat 12`, `4 d over`, `No answer`) in the colors above.
- **Buttons:** main action is the accent fill with white text. Secondary actions are a gray pill with link-colored text. Destructive actions are red with white text and always need confirmation.
- **Table:** for records the owner compares (status board, history, protection). 13 px gray headers, 15 px rows of about 44 px, a 1 px rule between rows, no outer border (the section is the container).
- **Suspense chart:** one row per finding. A gray bar from fix released to due date, its last 72 hours in orange, red past the due date, dashed gray for silence. A white line marks today. The due label sits after the bar in the status color.
- **Posture card:** the 56 px number, a stacked bar (green in policy, red out, gray no answer) with a dot legend, the 30-day step chart against a dashed target line, and the assets costing points.
- **Diffs:** old value struck through in tertiary text, new value beside it in green, with who changed it and when.
- **Metrics:** always with a comparison ("2 d 4 h, median of 6, window 7 d").

## 6. Screens

| Screen | Primary content |
|---|---|
| Overview | Posture card, tiles (findings, updates waiting, containers running, sources failing), due next, review. The updates tile opens Updates; the findings and containers tiles open their lists in place (a bottom sheet in the app) |
| Updates | Update all as the one main action; the waiting list numbered in run order with versions and the way back; the running steps; the history with Roll back |
| Glance | Hosts \| Connections. Hosts: table (CPU, memory and fullest-disk meters, containers up, sessions, failed units, uptime), signed in now, failed services; on the cover screen the table becomes a list with three meters per host. Connections: every port a host listens on or a container publishes, by device, by port or by protocol, with how far it reaches |
| Assets | List \| Map. Map: Internet and top-level systems, dependency arcs; tap a system to focus on what it uses, what uses it, what runs on it and the ports it serves. At phone width the focus stacks in one column |
| Asset | Header with status and actions, facts row, suspense timeline, what changes, findings, host (meters per disk), containers, listening, sessions, wiki card, node card, history with time-to-update chart |
| Changes | Updates per week, how updates run, history with rollback buttons |
| Backups | Protection table, backup storage, snapshots with roll back |
| Policy | Fix window table (tinted by urgency), asset credit, clock, weights, exposure sources |
| Settings | Side list of setting groups with a solid selected item. Remote access holds Tailscale (status tag, machine name, tailnet address, key expiry, switches, first-time sign-in link with a QR code) and the phone bridge (switch, paired phones, pairing code) |

**Meters.** A meter is a 72 px track in `--fill` with a neutral `--ink-2` fill and its value beside it. It turns `--bad` red at 90% and at no other point: utilization is not a status ladder, so there is no orange step.

## 7. Breakpoints and the Fold

| Width (CSS px) | Layout |
|---|---|
| 1280 and up | Full desktop: two-column rows (posture beside suspense, due next beside review) |
| About 880 (Fold open) | One column: posture with its chart in one row, the full suspense chart, the next actions. The first screen fits without scrolling |
| About 412 (Fold cover, phones) | Posture card, out of policy, due next. Navigation as a 4-item segmented control |

## 8. Phone app patterns

- **Cover:** large title, a line under it for connection state, content in rounded sections, a bottom navigation bar (Home, Glance, Assets, Review, Settings; Backups joins with milestone 2) with a solid accent pill on the current destination, and a count badge on Review.
- **Unfolded:** navigation rail on the left with its destinations at the bottom, where the thumb rests, list grouped by urgency in the middle with a solid gray selected row, detail on the right with the main action at the bottom.
- **Rows:** swipe left to reveal the row's main action. Tap opens detail.
- **Confirmations:** modal bottom sheet with a drag handle, what will go down, a typed-name field, Cancel and the action side by side.
- **No fake status bars** in mockups; leave the top inset empty.

## 9. Copy

Plain sentences, American spelling, verb plus object on buttons (`Update app`, `Roll back`, `Replicate now`). Errors name the cause and the way out. No exclamation marks, emoji, filler words, or explainer text under titles.
