# Add a shell or tool integration

Read `.claude/docs/shell-integrations.md` first: its rules apply to every integration.

1. Find how the tool gets the values. Prefer reading `ENVMGR_PROFILE` and the current-server file (no process). If it
   can only run a command, use `envmgr prompt status`, measure the cost and make that part opt-in.
2. Put the file in `commands/envmgr/integration/files/` (LF line endings). Embed it in `integration.go`, add a
   `tool...` constant, add it to `tools` (kept sorted) and a case in `render`.
3. For zsh, bash or fish code use the placeholders (`@SETHOME@`, `@READ@`, `@FISHCORE@`) filled by
   `promptcmd.ZshFill`, `FishFill` or `ZshParts`, never a second copy of the read logic. Quote the home with
   `shell.BashQuote`/`FishQuote`. A file meant to be appended with PowerShell stays ASCII.
4. Keep new shell behavior (right prompt, hook, aliases) off by default. Evaluate `envmgr` output only after checking
   that it is the expected code.
5. Update the `Use`/`Long` help of `integration print` with the exact install lines. If `--shell` or `--portable`
   applies, update the checks in `render` and the flag text.
6. Tests in `integration_test.go`: add the tool to `TestCommand` (tool list, embedded-home expectation, the expected
   completion order, any new placeholder) and test the file in its shell or tool, with a stand-in if needed. Cover a
   hostile name, a missing `envmgr` and a kept exit status.
7. Installable from the repository? Add the `--portable` output under `integrations/` and to `TestCommittedFiles`.
   After changing a source file, print the committed copies again.
8. Try it in the real tool with a temporary home (`HOME` and `ENVMGR_HOME`), in a container or WSL, never in your own
   shell profile.
9. Update `.claude/docs/shell-integrations.md` (table and Verification: say what was not run), README, CHANGELOG.
