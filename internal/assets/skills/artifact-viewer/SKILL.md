---
name: artifact-viewer
description: "Trigger: preview local image or PDF artifacts in-session. Serve bounded read-only artifacts over loopback with guarded links and a reveal action."
license: Apache-2.0
metadata:
  author: gentleman-programming
  version: "1.0"
---

# Artifact Viewer

## Activation Contract

Load when the user must see a local image or PDF artifact (screenshot, invoice, report, generated page) inside the session instead of an external app, or when a project asks for a local artifact viewer.

## Hard Rules

1. Bind to `127.0.0.1` only. Never `0.0.0.0`, a LAN address or any public interface.
2. Serve read-only from one bounded root directory. Resolve the requested path against that root, then resolve its real path and re-check both before reading bytes.
3. Deny anything outside the allowlist: extensions (`png`, `jpg`, `jpeg`, `webp`, `gif`, `pdf`), any dotfile segment, any `node_modules` segment, symlinks whose real path escapes the root, and sibling-prefix traps such as `../<root>2/x.png`.
4. Probe `/health` before reusing a daemon; let the OS choose a free port when the default is taken. Never assume a port is yours.
5. Bound rendering: cap PDF raster scale and page range. Reject non-finite, non-positive or over-ceiling values with `400`; fail closed with a clear error instead of hanging.
6. Gate every action endpoint (reveal in file manager) behind `POST` **and** a custom header. Never accept `GET`, and never answer `OPTIONS`, so no cross-origin preflight can reach it.
7. Post links, not raw bytes: one markdown link per artifact pointing at the viewer URL.

## Decision Gates

| Situation | Action |
| --- | --- |
| Host opens loopback links in an in-app preview | Link to `/viewer?path=<relative>` |
| Host can only open an external browser | State the URL and whether the daemon is running |
| Artifact type is not on the allowlist | Convert it or refuse; never widen the allowlist |
| Requested PDF scale exceeds the ceiling | Refuse and lower the scale; never raise the ceiling |

## Execution Steps

1. Pick one root directory; every served artifact stays inside it.
2. Start the loopback daemon with the endpoint set: `/health`, `/viewer`, `/file`, `/pdfinfo`, `/page`, `/reveal`.
3. Validate at the boundary: `path` through rule 3, page and scale through rule 5, duplicate query parameters rejected.
4. Serve images directly and rasterize PDF pages to images so zoom and pan share one viewer.
5. Write one behavior test per guard over the public HTTP interface: allowlist, dotfile, `node_modules`, traversal, sibling prefix, symlink escape, `/reveal` method and header, scale ceiling.
6. Hand the artifact over as a chat link and stop the daemon when the session ends.

## Output Contract

Return: root served, daemon URL, one markdown link per artifact, guards tested, and the commands run with their observed results.

## References

None.
