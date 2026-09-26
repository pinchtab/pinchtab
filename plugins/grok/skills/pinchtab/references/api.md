# PinchTab API Reference

Base URL for all examples: `http://localhost:9867`

> **CLI alternative:** All endpoints have CLI equivalents. Use `pinchtab help` for the full list. Examples are shown as `# CLI:` comments below.

## Agent Attribution

If an agent is calling the HTTP API directly, include `X-Agent-Id: <agent-id>` on the requests that should stay attributable to that agent.

Example:

```bash
curl -X POST /navigate \
  -H 'X-Agent-Id: agent-crawl-01' \
  -H 'Content-Type: application/json' \
  -d '{"url": "https://pinchtab.com"}'
```

Notes:

- CLI users should prefer `pinchtab --agent-id <agent-id> ...` instead of setting the header manually
- scheduler-submitted tasks reuse their `agentId` as `X-Agent-Id` when the task is executed
- omitted `tabId` resolves by caller identity: agent sessions use a session-scoped current tab, `X-Agent-Id` uses an agent-scoped current tab when no session is present, and anonymous requests use the shared global/default tab

## Auth, errors and ref tokens

- Every request needs `Authorization: Bearer <server.token>` (or `Authorization: Session ses_...`, see below); even `/health` answers 401 without it.
- A disabled capability answers 403 `<capability>_disabled` with `details.setting` and `details.remedy`. Off by default: `/evaluate` and `/wait` with `fn` (`security.allowEvaluate`), `/upload` (`allowUpload`), `/download` (`allowDownload`), memory snapshots (`allowMemory`).
- Refs belong to a vocabulary. `/snapshot`, `/capture`, `/extract` and `/a11y/audit` return `vocabularyToken` (also the `X-PinchTab-Vocab` header); `/find`, `/annotate`, `/action`, `/actions` and `/macro` send the header when they renumbered the tab's refs. Echo it as `"vocab"` in an `/action` body; a stale token — a newer snapshot, or a navigation since the snapshot — answers 409 `vocab_superseded`, which means re-snapshot. `X-PinchTab-Tab-Id` names the tab the server resolved.
- A selector that matches nothing answers 404 `element_not_found`. An element that matches but cannot take the action answers 422 (409 where noted) with a code naming why; only the two marked retryable are worth waiting on:
  - `not_editable` (retryable) — disabled; wait until the page enables it, then retry.
  - `not_visible` (retryable) — not rendered; `pinchtab wait <selector>`, then retry.
  - `not_focusable` — cannot take focus; target a control inside it.
  - `not_a_select` — custom dropdown; click the combobox, then the option.
  - `not_checkable` — not a checkbox, radio, switch or ARIA checkable; target one that is.
  - `not_uncheckable` — a checked radio; check another option in its group.
  - `not_fillable` — holds no text; use check/uncheck for a checkbox or radio, else a text-like input.
  - `element_replaced` — 422 from fill when the page replaced its document; 409 from any ref action whose stale ref recovered onto an element with another name (`details.originalRef`/`candidateRef`, `dispatched: false`). Re-snapshot and use the new ref.
- While a JavaScript dialog is open, page-touching routes (navigate, wait, find, evaluate, element reads, actions, storage, …) answer 409 `dialog_blocked` immediately, with `details.dialogType`/`dialogMessage`. Answer it with `POST /dialog {"action":"accept"|"dismiss","text":"..."}`, or pass `"dialogAction"` on the action that opens it.

## Navigate

```bash
# CLI: pinchtab nav https://pinchtab.com [--new-tab] [--block-images]
curl -X POST /navigate \
  -H 'Content-Type: application/json' \
  -d '{"url": "https://pinchtab.com"}'

# With options: custom timeout, block images, open in new tab
curl -X POST /navigate \
  -H 'Content-Type: application/json' \
  -d '{"url": "https://pinchtab.com", "timeout": 60, "blockImages": true, "newTab": true}'
```

The response `{"tabId","url","title","status","route"}` carries `status`, the HTTP status
the main document loaded with. A 404 or 500 page still loads and still answers 200 here:
read `status` before acting, or the next snapshot and click land inside an error page.
It is absent when no document response was observed.

## Snapshot (accessibility tree)

```bash
# CLI: pinchtab snap [-i] [-c] [-d] [-s main] [--max-tokens 2000]
# Full tree
curl /snapshot

# Interactive elements only (buttons, links, inputs) — much smaller
curl "/snapshot?filter=interactive"

# Limit depth
curl "/snapshot?depth=5"

# Smart diff — only changes since last snapshot (massive token savings)
curl "/snapshot?diff=true"

# Text format — indented tree, ~40-60% fewer tokens than JSON
curl "/snapshot?format=text"

# Compact format — one-line-per-node, 56-64% fewer tokens than JSON (recommended)
curl "/snapshot?format=compact"

# YAML format
curl "/snapshot?format=yaml"

# Scope to CSS selector (e.g. main content only)
curl "/snapshot?selector=main"

# Truncate to ~N tokens
curl "/snapshot?maxTokens=2000"

# Combine for maximum efficiency
curl "/snapshot?format=compact&selector=main&maxTokens=2000&filter=interactive"

# Disable animations before capture
curl "/snapshot?noAnimations=true"

# Write to file
curl "/snapshot?output=file&path=snapshots/snapshot.json"
```

Returns `{url, title, nodes, count, vocabularyToken}`; each node carries `ref`, `role`, `name`, `depth` and, when present, `value`. `output=file` paths are relative to the server state dir; absolute paths are refused with 400.

**Token optimization**: Use `?format=compact` for best token efficiency. Add `?filter=interactive` for action-oriented tasks (~75% fewer nodes). Use `?selector=main` to scope to relevant content. Use `?maxTokens=2000` to cap output. Use `?diff=true` on multi-step workflows to see only changes. Combine all params freely.

## Act on elements

```bash
# CLI: pinchtab click e5 / pinchtab type e12 hello / pinchtab press Enter
# Click by ref (normal click path; omit mode)
curl -X POST /action -H 'Content-Type: application/json' \
  -d '{"kind": "click", "ref": "e5"}'

# Bypass occlusion on the target element
curl -X POST /action -H 'Content-Type: application/json' \
  -d '{"kind": "click", "ref": "e5", "mode": "dom"}'
curl -X POST /action -H 'Content-Type: application/json' \
  -d '{"kind": "click", "ref": "e5", "mode": "dispatch"}'

# Type into focused element (click first, then type)
curl -X POST /action -H 'Content-Type: application/json' \
  -d '{"kind": "click", "ref": "e12"}'
curl -X POST /action -H 'Content-Type: application/json' \
  -d '{"kind": "type", "ref": "e12", "text": "hello world"}'

# Press a key
curl -X POST /action -H 'Content-Type: application/json' \
  -d '{"kind": "press", "key": "Enter"}'

# Focus an element
curl -X POST /action -H 'Content-Type: application/json' \
  -d '{"kind": "focus", "ref": "e3"}'

# Fill (set value directly, no keystrokes)
curl -X POST /action -H 'Content-Type: application/json' \
  -d '{"kind": "fill", "selector": "#email", "text": "user@pinchtab.com"}'

# Hover (trigger dropdowns/tooltips)
curl -X POST /action -H 'Content-Type: application/json' \
  -d '{"kind": "hover", "ref": "e8"}'

# Move pointer without clicking
curl -X POST /action -H 'Content-Type: application/json' \
  -d '{"kind": "mouse-move", "ref": "e8"}'

# Press and release a mouse button
curl -X POST /action -H 'Content-Type: application/json' \
  -d '{"kind": "mouse-down", "button": "left"}'
curl -X POST /action -H 'Content-Type: application/json' \
  -d '{"kind": "mouse-up", "button": "left"}'

# Wheel at an element or coordinates
curl -X POST /action -H 'Content-Type: application/json' \
  -d '{"kind": "mouse-wheel", "ref": "e8", "deltaY": 240}'
curl -X POST /action -H 'Content-Type: application/json' \
  -d '{"kind": "mouse-wheel", "x": 400, "y": 320, "deltaY": -320}'

# Select dropdown option (by value or visible text)
curl -X POST /action -H 'Content-Type: application/json' \
  -d '{"kind": "select", "ref": "e10", "value": "option2"}'

# Scroll to element
curl -X POST /action -H 'Content-Type: application/json' \
  -d '{"kind": "scroll", "ref": "e20"}'

# Scroll by pixels (infinite scroll pages)
curl -X POST /action -H 'Content-Type: application/json' \
  -d '{"kind": "scroll", "scrollY": 800}'

# Jump to the end of the page ("top" jumps back)
curl -X POST /action -H 'Content-Type: application/json' \
  -d '{"kind": "scroll", "scrollTo": "bottom"}'

# Click and wait for navigation (link clicks)
curl -X POST /action -H 'Content-Type: application/json' \
  -d '{"kind": "click", "ref": "e5", "waitNav": true}'
```

Notes:

- click behavior works like this: omit `mode` for the normal click path, use `mode:"dom"` for `element.click()`, or `mode:"dispatch"` for synthetic click events
- treat `mode` as a broad low-level escape hatch; bypassing occlusion is the common case
- `mode` and `humanize:true` are mutually exclusive
- selector-based click and double-click paths resolve through backend node IDs before dispatching pointer events
- low-level pointer actions accept `ref`, `selector`, `nodeId`, or `x`/`y`
- `mouse-down` and `mouse-up` accept `button` with `left`, `right`, or `middle`
- `mouse-wheel` accepts `deltaX` and `deltaY`; when omitted, legacy `scrollX` / `scrollY` still work
- `mouse-down`, `mouse-up`, and `mouse-wheel` use the current pointer position when you do not pass a fresh target

## Wait for page state

```bash
# CLI: pinchtab wait 'text:Done' / pinchtab wait --url '**/dashboard' (the glob must match the URL's end)
curl -X POST /wait -H 'Content-Type: application/json' \
  -d '{"selector":"text:Done","timeout":15000}'

curl -X POST /wait -H 'Content-Type: application/json' \
  -d '{"url":"**/dashboard","timeout":15000}'

curl -X POST /wait -H 'Content-Type: application/json' \
  -d '{"load":"networkidle","timeout":15000}'

curl -X POST /wait -H 'Content-Type: application/json' \
  -d '{"fn":"document.readyState === \"complete\"","timeout":15000}'
```

## Inspect tab state

```bash
# Lightweight live tab/page runtime state for a tab
curl "/tabs/TAB_ID/state"
```

Returns:

- `tabId`, `url`, `title`
- `dialogPresent` and optional `dialog`
- `load.readyState`, `load.navigationInProgress`, optional `load.networkIdle`, and derived `load.state`
- `actionability` as one of:
  - `ready` — no known blocker
  - `caution` — page is still settling/loading
  - `blocked` — a dialog is pending and action routes should not proceed

Use this when you need a cheap health/readiness probe for a tab without pulling a full accessibility snapshot.

This is live tab runtime state, not the saved browser state managed by `pinchtab state ...` and the `/state/*` endpoints.

## Inspect current full browser state

```bash
# Gated full state for the current tab or an explicit tabId
curl "/state"
curl "/state?tabId=TAB_ID"
```

Returns:

- `tabId`, `url`, `title`
- `cookies` (a count unless `security.allowCookies` is on)
- `storage` grouped by origin with `local` and `session`
- `origins` and `metadata` such as origin and user agent

This is the richer low-level browser-state view and is gated by `security.allowStateExport`.

## Save and reuse browser state

```bash
curl -X POST /state/save -H "Content-Type: application/json" -d '{"name":"login"}'
curl -X POST /state/load -H "Content-Type: application/json" -d '{"name":"login"}'
```

Saving an existing name overwrites it: the reply's `replaced` is `true`, and `previousSavedAt` names when the overwritten state was saved (plaintext states only). Pick a new name to keep the old state.

## Batch actions

```bash
# Execute multiple actions in sequence
curl -X POST /actions -H 'Content-Type: application/json' \
  -d '{"actions":[{"kind":"click","ref":"e3"},{"kind":"type","ref":"e3","text":"hello"},{"kind":"press","key":"Enter"}]}'

# Stop on first error (default: false)
curl -X POST /actions -H 'Content-Type: application/json' \
  -d '{"tabId":"TARGET_ID","actions":[...],"stopOnError":true}'
```

## Extract text

```bash
# CLI: pinchtab text [--raw]
# Readability mode (default) — strips nav/footer/ads
curl /text

# Raw innerText
curl "/text?mode=raw"
```

Returns `{url, title, text}`. Cheapest option (~1K tokens for most pages).

Default mode picks the first **visible** `<article>` / `[role="main"]` / `<main>` (skips `display:none`) and strips nav/footer/ads. Use `mode=raw` for full `innerText`, or `/snapshot` for structured UI text like prices and button labels.

## PDF export

Prefer returning base64 or raw bytes unless the user explicitly wants a file written to disk.
When writing to disk, use a safe temporary or workspace path.

```bash
# CLI: pinchtab pdf --tab TAB_ID [-o file.pdf] [--landscape] [--scale 0.8]
# Returns base64 JSON
curl "/tabs/TAB_ID/pdf"

# Raw PDF bytes
curl "/tabs/TAB_ID/pdf?raw=true" -o page.pdf

# Save to disk in a safe temp location
curl "/tabs/TAB_ID/pdf?output=file&path=exports/page.pdf"

# Landscape with custom scale
curl "/tabs/TAB_ID/pdf?landscape=true&scale=0.8&raw=true" -o page.pdf

# Custom paper size (Letter: 8.5x11, A4: 8.27x11.69)
curl "/tabs/TAB_ID/pdf?paperWidth=8.5&paperHeight=11&marginTop=0.5&marginLeft=0.5&raw=true" -o custom.pdf

# Export specific pages
curl "/tabs/TAB_ID/pdf?pageRanges=1-5&raw=true" -o pages.pdf

# With header/footer
curl "/tabs/TAB_ID/pdf?displayHeaderFooter=true&headerTemplate=%3Cspan%20class=title%3E%3C/span%3E&raw=true" -o header.pdf

# Accessible PDF with document outline
curl "/tabs/TAB_ID/pdf?generateTaggedPDF=true&generateDocumentOutline=true&raw=true" -o accessible.pdf

# Honor CSS page size
curl "/tabs/TAB_ID/pdf?preferCSSPageSize=true&raw=true" -o css-sized.pdf
```

**Query Parameters:**

| Param | Type | Default | Description |
|-------|------|---------|-------------|
| `paperWidth` | float | 8.5 | Paper width in inches |
| `paperHeight` | float | 11.0 | Paper height in inches |
| `landscape` | bool | false | Landscape orientation |
| `marginTop` | float | 0.4 | Top margin in inches |
| `marginBottom` | float | 0.4 | Bottom margin in inches |
| `marginLeft` | float | 0.4 | Left margin in inches |
| `marginRight` | float | 0.4 | Right margin in inches |
| `scale` | float | 1.0 | Print scale (0.1–2.0) |
| `pageRanges` | string | all | Pages to export (e.g., `1-3,5`) |
| `displayHeaderFooter` | bool | false | Show header and footer |
| `headerTemplate` | string | — | HTML template for header |
| `footerTemplate` | string | — | HTML template for footer |
| `preferCSSPageSize` | bool | false | Honor CSS `@page` size |
| `generateTaggedPDF` | bool | false | Generate accessible/tagged PDF |
| `generateDocumentOutline` | bool | false | Embed document outline |
| `output` | string | JSON | `file` to save to disk, default returns base64 |
| `path` | string | auto | Destination path (prefer temp or workspace paths with `output=file`) |
| `raw` | bool | false | Return raw PDF bytes instead of JSON |

Wraps `Page.printToPDF`. Prints background graphics by default.

## Download files

Downloads can contain private content from the active browser session. Require the user to name the source and destination, and save only to an approved workspace or temporary path.

```bash
# Returns base64 JSON by default (uses the active browser session)
curl "/download?url=https://site.com/report.pdf"

# Raw bytes (pipe to file)
curl "/download?url=https://site.com/image.jpg&raw=true" -o image.jpg

# Save directly to disk in a safe temp location
curl "/download?url=https://site.com/export.csv&output=file&path=exports/export.csv"
```

## Upload files

Only upload a local file the user explicitly provided or approved for the named destination.

```bash
# Upload a local file to a file input
curl -X POST "/upload?tabId=TAB_ID" -H "Content-Type: application/json" \
  -d '{"selector": "input[type=file]", "paths": ["uploads/user-approved-photo.jpg"]}'

# `paths` are relative files that already exist under <stateDir>/uploads/; absolute paths are refused

# Upload base64-encoded data
curl -X POST /upload -H "Content-Type: application/json" \
  -d '{"selector": "#avatar-input", "files": ["data:image/png;base64,iVBOR..."], "fileNames": ["avatar.png"]}'
```

Sets files on `<input type=file>` elements via CDP. Fires `change` events. Selector defaults to `input[type=file]` if omitted.

`fileNames` is index-aligned with `files` and is the name the page reads from `file.name`. Send it whenever you know the filename: without it a file arrives as `upload-<i>.bin`, and forms that gate on the extension (`accept=".csv"`, `file.name.endsWith(".pdf")`) reject it. Content sniffing fills the gap only for formats with magic bytes — png, jpeg, gif, webp, pdf — never for csv, json, txt, md or html. The CLI sends it automatically.

## Screenshot

```bash
# CLI: pinchtab ss [-o file.jpg] [-q 80]
# Returns raw JPEG (default)
curl "/screenshot?raw=true" -o screenshot.jpg
curl "/screenshot?raw=true&quality=50" -o screenshot.jpg

# Returns raw PNG
curl "/screenshot?raw=true&format=png" -o screenshot.png

# Returns raw JPEG of the entire scrollable document (not just the viewport)
curl "/screenshot?raw=true&beyondViewport=true" -o fullpage.jpg
```

## Recording

Record browser activity as a video file. Requires `security.allowScreencast: true`.

```bash
# CLI: pinchtab record start output.gif [--fps 2] [--quality 80] [--scale 1.0]
# Start recording
curl -X POST /record/start -H 'Content-Type: application/json' \
  -d '{"format":"gif","fps":5,"quality":80}'

# Check status
curl /record/status

# Stop: returns JSON {status:"encoding", path, format, frames}; encoding finishes in the background
# under <stateDir>/recordings — poll /record/status. {"discard":true} drops the frames.
curl -X POST /record/stop
```

Formats: `gif` (always available), `webm` and `mp4` (require ffmpeg). One active recording per instance.

## Find and extract

```bash
# CLI: pinchtab find "sign in button"
curl -X POST /find -H 'Content-Type: application/json' \
  -d '{"query": "sign in button", "threshold": 0.3, "topK": 3}'

# CLI: pinchtab extract --schema product.schema.json
curl -X POST /extract -H 'Content-Type: application/json' \
  -d '{"schema": {"type":"object","properties":{"price":{"type":"number"}}}, "scope": "role:main", "maxItems": 100}'
```

`/extract` returns typed `data` plus per-field `ref`, `score` and `confidence`. `scope` (and a property's `x-pinchtab-hint`/`x-pinchtab-scope`) takes a ref (`e12`), `role:`, `text:` or a plain query; CSS and XPath are refused with 400. See docs/reference/extract.md.

## Evaluate JavaScript

Use this sparingly. Prefer `text`, `snapshot`, and normal actions first.
Default to read-only DOM inspection and avoid reading cookies, localStorage, or unrelated page secrets unless the user explicitly asks for that behavior. `/evaluate` requires `security.allowEvaluate: true` (default off; 403 `evaluate_disabled` otherwise).

```bash
# CLI: pinchtab eval "document.title"
curl -X POST /evaluate -H 'Content-Type: application/json' \
  -d '{"expression": "document.title"}'

# Resolve a returned promise before responding
curl -X POST /evaluate -H 'Content-Type: application/json' \
  -d '{"expression": "Promise.resolve(document.title)", "awaitPromise": true}'
```

Set `awaitPromise: true` when the expression returns a promise and you want the resolved value. If omitted, behavior stays unchanged.

## Tab management

```bash
# CLI: pinchtab tabs / pinchtab nav <url> --new-tab / pinchtab tabs close <id>
# List tabs
curl /tabs

# Open new tab
curl -X POST /tab -H 'Content-Type: application/json' \
  -d '{"action": "new", "url": "https://pinchtab.com"}'

# Close tab
curl -X POST /close -H 'Content-Type: application/json' \
  -d '{"tabId": "TARGET_ID"}'
# Omit tabId to close the current/default tab.
curl -X POST /close -H 'Content-Type: application/json' -d '{}'

# Or use the tab-scoped route
curl -X POST /tabs/TARGET_ID/close
```

Multi-tab: pass `?tabId=TARGET_ID` to snapshot/screenshot/text, or `"tabId"` in POST body. Explicit tab IDs always override and update the caller's current-tab scope.

## Tab-specific endpoints

Most page endpoints have tab-scoped variants using `/tabs/{id}/...` (root-only exceptions include `/macro`, `/console`, `/errors`, `/record/*`, `/clipboard/*`; see docs/endpoints.md):

```bash
# Navigate a specific tab
curl -X POST /tabs/TARGET_ID/navigate \
  -H 'Content-Type: application/json' \
  -d '{"url": "https://pinchtab.com"}'

# Snapshot a specific tab
curl "/tabs/TARGET_ID/snapshot"
curl "/tabs/TARGET_ID/snapshot?filter=interactive&format=compact"

# Screenshot a specific tab
curl "/tabs/TARGET_ID/screenshot?raw=true" -o tab-screenshot.jpg

# Extract text from a specific tab
curl "/tabs/TARGET_ID/text"

# Action on a specific tab
curl -X POST /tabs/TARGET_ID/action \
  -H 'Content-Type: application/json' \
  -d '{"kind": "click", "ref": "e5"}'

# Batch actions on a specific tab
curl -X POST /tabs/TARGET_ID/actions \
  -H 'Content-Type: application/json' \
  -d '{"actions": [{"kind": "click", "ref": "e3"}, {"kind": "type", "ref": "e3", "text": "hello"}]}'

# Wait on a specific tab
curl -X POST /tabs/TARGET_ID/wait \
  -H 'Content-Type: application/json' \
  -d '{"selector":"text:Done","timeout":15000}'

# Pause automation for manual intervention
curl -X POST /tabs/TARGET_ID/handoff \
  -H 'Content-Type: application/json' \
  -d '{"reason":"human_verification","timeoutMs":120000}'

# Inspect or resume handoff state
curl /tabs/TARGET_ID/handoff
curl -X POST /tabs/TARGET_ID/resume \
  -H 'Content-Type: application/json' \
  -d '{"status":"completed"}'
```

These are equivalent to using `?tabId=TARGET_ID` on top-level endpoints but follow REST conventions. The tab ID comes from `/tabs` or from the `tabId` field in navigate/tab creation responses.

`GET /tabs/{id}/handoff` returns the current status for that tab. `POST /tabs/{id}/resume` clears `paused_handoff` and can carry resume metadata such as `status` or `resolvedData`.

## Tab locking (multi-agent)

```bash
# Lock a tab (default 10 min; timeoutSec overrides). Returns {locked, owner, expiresAt}; conflicts are 409
curl -X POST /lock -H 'Content-Type: application/json' \
  -d '{"tabId": "TARGET_ID", "owner": "agent-1", "timeoutSec": 60}'

# Unlock
curl -X POST /unlock -H 'Content-Type: application/json' \
  -d '{"tabId": "TARGET_ID", "owner": "agent-1"}'
```

Locked tabs show `owner` and `lockedUntil` in `/tabs`. Returns 409 on conflict.

## Cookies

Cookie values are session credentials. Cookie endpoints are disabled by default (`security.allowCookies: false`); enable them only for an explicitly approved cookie-inspection, cookie-injection, or cookie-clearing task. Do not log, copy, or send cookie values to untrusted contexts.

```bash
# Get cookies for current page (requires security.allowCookies=true)
curl /cookies

# Set cookies (requires security.allowCookies=true)
curl -X POST /cookies -H 'Content-Type: application/json' \
  -d '{"url":"https://pinchtab.com","cookies":[{"name":"session","value":"abc123"}]}'

# Delete one cookie by name (url/domain/path optional; defaults to the tab's current page)
curl -X DELETE '/cookies?name=session'
curl -X DELETE '/cookies?name=session&domain=pinchtab.com&path=/'

# Clear every cookie in the browser (requires security.allowCookies=true)
curl -X DELETE /cookies
```

## Network Export

Network captures and exports can contain private URLs, response bodies, cookies, and authorization headers. Obtain explicit user approval before collecting or exporting them, preserve the default redaction, store artifacts only in an approved path, and delete them when the task ends.

```bash
# Export as HAR 1.2 (stream to response)
curl /network/export?format=har

# Export as NDJSON (one JSON per line)
curl /network/export?format=ndjson

# Save to server-side file
curl "/network/export?format=har&output=file&path=session.har"

# Include response bodies (10 MB cap per entry)
curl "/network/export?format=har&body=true"

# Live streaming export (entries written to file as they arrive)
curl -N "/network/export/stream?format=ndjson&path=live.ndjson"

# Tab-scoped
curl /tabs/TAB_ID/network/export?format=har
```

All standard network filters apply: `filter`, `method`, `status`, `type`, `limit`.

Response bodies require `security.allowNetworkIntercept`. With it off, `/network` and `/network/stream` drop `responseBody` and `base64Encoded` (keeping `bodyRetained` and sizes), and `/network/{requestId}`, `/network/export?body=true` and `/network/export/stream?body=true` answer 403 `network_intercept_disabled`.

Formats are pluggable. `GET /network/export?format=unknown` returns 400 `{"code": "unknown_format", "available": ["har", "ndjson"]}`.

## Clipboard

A server-side store, not the page's clipboard: page copy events do not reach it and Ctrl+V does not read it. `POST /clipboard/paste` fires a `paste` event with the stored text on the focused element of the tab (`tabId` in the body) and inserts the text unless the page handled the event; it answers 409 `clipboard_no_focus` when nothing is focused. `GET /clipboard/paste` is a deprecated alias of `GET /clipboard/read`. Gated by `security.allowClipboard`.

```bash
curl -X POST /clipboard/write -d '{"text":"hello"}'
curl -X POST /clipboard/paste -d '{"tabId":"TARGET_ID"}'
```

## Memory

`GET /memory` returns JS heap usage (`?gc=true` collects first). `POST /memory/snapshot` writes a heap snapshot under the state dir, `GET /memory/snapshot/{snapshotId}/summary` lists top constructors, and `GET /memory/compare?base=ID&head=ID` reports per-constructor growth; these three need `security.allowMemory`. See docs/reference/memory.md.

## Health check

```bash
curl /health
```

## Session Auth

If the user already gives you an agent session token, send it as:

```bash
curl -H "Authorization: Session ses_..." /health
```
