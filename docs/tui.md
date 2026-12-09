# TUI reference

NimCode's interface is a Bubble Tea application with three responsive regions.

## Layout

- **Left navigation** (about 24% of width, clamped 18-30, hidden below 100 columns):
  the NimCode monogram, brand, tagline, and Home / Commands / Tools /
  Sessions / Settings / About.
- **Center workspace** (dominant): workspace header, home dashboard or
  conversation viewport, optional suggestion panel, prompt composer, status bar.
- **Right contextual sidebar** (about 20%, clamped 24-38, hidden below 84
  columns or with `ctrl+b`): execution, model, usage, performance, workspace,
  tools, memory, review, and activity groups.

The home dashboard centers vertically when there is room and is replaced by
the conversation as soon as a message exists.

## Prompt composer

- Multi-line editor that grows to a maximum height and scrolls internally.
- `enter` sends; `ctrl+j` (or `shift+enter` where supported) inserts a newline.
- `tab` completes a command suggestion or toggles focus.
- `↑`/`↓` recall history when the input is empty.
- Footer shows live keybindings, matching slash commands, character/line
  counts, and the active provider/model.
- Slash suggestions: `↑`/`↓` navigate, `tab` accepts, `esc` dismisses.

## Sessions

- `alt+n` or the header `+ New` creates a session.
- `alt+s` or the navigation Sessions entry opens the switcher (↑/↓, enter).
- `/sessions`, `/session new|switch|rename|close|status|pause|resume|archive`.

## Execution feedback

While a run is active the composer shows the real state (thinking, the tool
being executed, or awaiting approval) with elapsed time and a cancel hint.
Completed runs post a summary (duration, tools, input/output tokens) and are
listed by `/runs`. Failures render an actionable panel with cause and a
suggested action.

## Context metrics

Context usage is shown only when known. With no configured capacity the UI
prints the token count and "capacity unknown" instead of an invalid
`used / 0` ratio or a progress bar. Token counts come from provider metadata;
anything estimated is labelled as such.

## Updates

When a newer GitHub release exists, a strip appears under the header with the
current and latest versions, the update command, and the release URL.
`alt+u` dismisses it for that version. Nothing is downloaded or executed
automatically. `nimcode update` checks on demand.

## Themes

Navy (default), Terminal, Light, Catppuccin Mocha, Tokyo Night, Monochrome, and Obsidian Violet via
`/theme`. Every component uses the theme's semantic colors.

## Status bar

One line, state-dependent: `● Ready` with provider, model, and command hint;
`◉ Working` with elapsed time and tool count while running; `✗ Failed` after an
error. Git branch and workspace path are right-aligned.

## Key shortcuts

```
enter send          ctrl+j newline        tab complete/focus
ctrl+p palette      ctrl+b sidebar        ctrl+o expand tools
ctrl+g next tool    shift+tab mode        alt+n new session
alt+s sessions      alt+u dismiss update  ctrl+c cancel/quit
pgup/pgdn scroll    j/k scroll (conversation focus)
```

## Known limitations

- Terminal-emulator or compositor transparency cannot be controlled by the
  application; disable it in the terminal for a fully opaque background.
- NVIDIA is identified with green text, not its logo (NimCode is independent).
- Integration and continuity views currently render through the conversation
  and command panels rather than separate full-screen pages.
- Rendering is covered by behavioral tests, not golden snapshots.
