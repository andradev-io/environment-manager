# Add a TUI screen (tab)

The TUI (`envmgr tui`, see `.claude/docs/tui.md`) is an `App` frame around a list of `Screen` values; each screen is one tab. Use this to add, for example, a Remotes or Parents screen.

## Steps

1. Create `internal/tui/<name>.go` with a type implementing `Screen` (`internal/tui/screen.go`):
   - `Title()`: tab label.
   - `Update(msg)`: handle `tea.KeyMsg` and your own messages. Keys arrive after the App's global keys: `ctrl+c` always quits; `q`, `esc`, `?`, `tab`, `shift+tab` are global only while `Capturing()` is false.
   - `View(width, height)`: render exactly `width x height` or less. Use the helpers in `text.go` (`block`, `pad`, `fit`, `window`, `wrapLines`, `printable` for untrusted text such as values or names from the network).
   - `Capturing()`: true while a text input, confirmation or notice owns the keyboard.
   - `Status()`, `ShortHelp()`, `FullHelp()`: status line, bottom help bar hints, `?` overlay entries.
   - Optional: `Shower` (`OnShow() tea.Cmd`, called when the tab becomes active: start a first load there, not in `New`, if it runs a program or the network) and `KeyClaimer` (`ClaimsKey(key)`: take a global key such as `esc` or `tab` in the current state, e.g. esc to cancel a check that leaves the other keys free).
2. Share state through `*env` (store, shell kind, lookup, styles, copy, jobs, checker, terminal). Add a field there (and to `Options` if the command must provide it, copied in `New`) rather than using globals; keep I/O behind an interface or func field so tests can stub it.
3. Register the screen in `New` in `internal/tui/tui.go`: append to `screens` (the comment "Extension point" marks the spot). The header shows the tab automatically; `tab` / `shift+tab` switch.
4. Output contract: never write to stdout. To end the program with shell code, return `exitCmd(Result{Action: ..., Code: ..., Message: ...})`; `commands/envmgr/tui` prints `Code` to stdout and `Message` to stderr. If `env.stdoutTTY` is true, show the one-liner instead of exiting (see `profilesScreen.showNotice`).
5. Long-running work (a program, the network, the OS key store): never in `Update` or `View`. Start it with `jb, cmd := s.env.jobs.start(func(ctx context.Context, gen uint64) tea.Msg {...})` (`working.go`) and return `cmd`; keep `jb`. The work function gets a context that esc, quit and `App.Shutdown` cancel, must return soon after it ends, and must touch no screen state. Put `gen` in the result message and drop a result whose `gen` is not the job you keep (it was cancelled). Every non-key message is sent to **all** screens, so ignore messages that are not yours. To cancel: `s.env.jobs.cancel(jb)`, then `s.env.holdEsc()` when esc did it (so a second esc does not quit). Show progress and errors in `Status()`; for a ticking elapsed time use `s.env.tick` (nil in tests). Escape every untrusted text with `printable`; refuse unsafe typed or pasted text with `inputSafe`.
   - To hand the terminal to a program (like the Secrets tab's `gopass setup`): build the `*exec.Cmd`, wrap it with `newTerminalCommand(cmd, s.env.terminal, name, intro...)` (`exec.go`; errors when there is no terminal) and return `s.env.exec(tc, callback)`. Never set its stdout to envmgr's stdout; never put a secret or URL in `name`.
6. Styles: add any new style to `Styles` in `styles.go` using `lipgloss.AdaptiveColor`, and pair color with a text marker.
7. Tests: add `internal/tui/<name>_test.go` using the harness in `tui_test.go` (`newHarness`, `keys`, `typeText`, `view`, `checkFits`). The harness runs commands synchronously; set `h.hold = true` to keep them in `h.held` and run them later (cancel before, during or after the work). Gopass comes from `fakecheck_test.go` (`readyChecker`, `missingChecker`), never a real one. Select the screen with `h.keys("tab")`. Cover navigation, every mutation (assert the store or a fake), invalid input, cancel and late results, and that views fit small sizes.
8. Docs: add the screen and its keys to `.claude/docs/tui.md`.
9. Verify: `gofmt -l internal/tui`, `go vet ./internal/tui ./commands/envmgr/tui`, `go test -buildvcs=false -count=1 ./internal/tui ./commands/envmgr/tui`.
