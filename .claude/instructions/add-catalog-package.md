# Add or change a built-in catalog package

The built-in catalog is the data in `internal/packages/catalog/builtin/`: one source file per package in `packages/<name>.yaml`, the retired-name list `retired.yaml`, and the generated `index.json`, which is the only part compiled into envmgr. Format and rules: `.claude/docs/packages.md` ("Catalog source files", "Built-in catalog").

## 1. Edit the source file

- One file per package, named exactly `<name>.yaml` (lower case, `.yaml`, the same as its `name` key). Start from an existing file such as `bat.yaml`.
- Required: `schema: 1`, `name`, `description` (one line, at most 200 characters), `homepage` (https). Then `binaries`, `sources` and/or `manual`; a package needs at least one source or one manual entry.
- Strict YAML: spaces only (no tab anywhere), every key and value on one line (no `|` or `>`, no quoted value that wraps), no anchors, aliases or tags. Quote values YAML would read as something else (`"1"`, `"24.04"`).
- Keep the header comment saying where the ids come from, and a comment on any source that is unusual.

## 2. Ids: only confirmed ones

- Add an id only when it was found in that manager's own index (the package-mapping spike's `truth` in `.claude/tools/spikes/package-mapping/packages.json`, or a later check that is written down). An id that is not confirmed is left out, not guessed; use a `manual` note instead (as `gnupg.yaml` does).
- Say in a comment what was measured where. apt ids were measured on Debian 13 and Ubuntu 26.04 only.
- **dnf:** every dnf source must be `when: {minVersion: {fedora: "1"}}` (Fedora itself only; `TestBuiltinDnfFedoraOnly` fails otherwise).
- **flatpak:** none (`TestBuiltinIDs` fails on any flatpak id until one is confirmed).
- **scoop:** a `bucket`, `main` or `extras` only.
- Never `apt: gopass` (deny list). No scripts, repositories, taps or PPAs: the format has no field for them.
- When a distribution renames the binary, give the source its own `binaries` (apt bat: `[batcat]`).
- Leaving a package out is fine; removing one that was released means adding its name to `retired.yaml` (`{name: ..., reason: ...}`), so the name never comes back as another program.

## 3. Validate, then regenerate the index

Optional quick check of the source files with the same rules (`catalog.Validate`), from the repository root; it writes nothing:

```
go run -buildvcs=false . packages catalog validate internal/packages/catalog/builtin/packages --retired internal/packages/catalog/builtin/retired.yaml
```

Do not write the built-in index with `envmgr packages catalog build`: its fixed meta (`builtinMeta`) lives in `builtin.go`, and the test below is what writes and checks `index.json`.

```
go test -buildvcs=false ./internal/packages/catalog -run TestBuiltinIndexUpToDate -update
```

Run the Go tests with gopass removed from `PATH` (see the project `CLAUDE.md`). The command writes `builtin/index.json`; commit it with the YAML change. Without `-update`, `TestBuiltinIndexUpToDate` fails while the committed index is stale and prints this command.

## 4. Update the tests that pin the catalog

- A new or removed package: the package list in `TestBuiltin` (`builtin_test.go`).
- A changed special case: `TestBuiltinSection5`, `TestBuiltinBinaryOverrides`, `TestBuiltinPlansRepresentative` (`builtin_plan_test.go`).

Then run `go test -buildvcs=false ./internal/packages/...`. `TestBuiltinPlansOnEveryMachine` plans the whole catalog on every machine fixture and builds every command.

## 5. Revision

`builtinMeta` in `internal/packages/catalog/builtin.go` holds the catalog id, the revision and a fixed generated time. The revision only grows. Raise it when data changes after the current revision was released (revision 1 was released in `v1.0.0-beta.2`), then regenerate and update the revision checked in `TestBuiltin`. (The comment in `builtin.go` asks to raise it with any data change; raising it more often than needed does no harm, since it only has to grow.)

## 6. Docs

Update the package list, gaps and rules in `.claude/docs/packages.md` ("Built-in catalog"), and the open items there if the change confirms or adds one.
