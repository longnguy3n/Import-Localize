# Import Localize — desktop UI

The application is an operating tool for moving localization between Unity locale assets and Google Sheets. Its primary design goal is to make the next action and its data target clear, while leaving most space to the files or records being reviewed.

## Structure

- **Sheet ↔ Unity** is the only workflow and is always open. Offer both directions within its view. Keep its source and destination controls together with its live status and primary action. Reviews open as popups over the workflow.
- Place the spreadsheet link, the Unity locale folder and settings outside the workflow. Show the folder scan's file count, names and errors.
- Pair endpoints by their role and full locale code. Show the resolved pairs before applying Unity changes. A reordered list must still write to the same locale. Keep settings accessible from every idle view.
- Retain all existing import/export semantics, confirmation dialogs and backup paths.
- Show a concise summary first. Place lengthy instructions, advanced settings and detailed logs behind labeled disclosure controls. Errors reveal relevant detail automatically.
- Distinguish pending Desc annotations from an applied export. Review decisions belong to the current spreadsheet session, language and key.
- Reserve the main accent for the next action. In Unity the emphasis changes from preview to apply only after a valid plan exists. Close/cancel remain neutral; stop/destructive actions are distinct.

## Visual system

- Apply **UU DS · Cam** to the page shown by Wails in WebView2. Use standard HTML controls, Segoe UI, the product mark and Compact desktop density.
- Semantic colors are the CSS variables at the top of `go/frontend/style.css`. Shared controls, tables and dialogs live in `go/frontend/core.js`; each review popup is one function in `go/frontend/dialogs.js`. Use the existing `primary`, `danger` and `muted` classes.
- Insert localization text only as text nodes through `el()`, never as HTML.
- Keep header separators, resize handles, scrollbars and keyboard focus visible. Semantic table colors require readable foregrounds.
- No decorative shadows on top of bordered main panels. Use spacing and labels to separate controls.
- Preserve user-adjusted column widths, key/file selection and scroll position where possible. Do not rebuild tables just to update write status.

## Validation

Review actual rendering at 660×700 and 1100×850 for the main workspace, plus normal/narrow/expanded feature dialogs. Check empty, populated, selected, busy, completed and error states. Run `go run ./cmd/release` for the tests and the EXE self-test. Visual checks use the demo build, or the real app with an isolated `APPDATA` folder.
