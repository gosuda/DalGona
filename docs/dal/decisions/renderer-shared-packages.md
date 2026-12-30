# Renderer shared packages

## Invariant

`internal/dal/document` MUST remain a leaf package for typed Markdown document state, Replica projection, source mapping, and selection copy. `internal/fontfaces` MUST remain an embed-only leaf package for shared font assets. `internal/figureassets` MUST remain an embed-only leaf package for the pinned figure engines and their manifest verification. `internal/dal/diagramtheme` MUST remain a leaf package for the shared design palette names, values, and name/dark resolution. All four MUST NOT import `internal/dalgona` or any other module package.

## Scope

This decision applies to `internal/dal/document`, `internal/fontfaces`, `internal/figureassets`, `internal/dal/diagramtheme`, their depguard rules in `.golangci.yml`, and their renderer consumers (`internal/dal/figure`, `internal/dal/rpcserver`, `internal/dal/diagram`, terminal tests, and the Gio desktop). The document package owns append-only source retention, Marksani stream patches, replica conversion, and byte-exact copy. The font package owns embedded display and math faces shared by headless workers and the Gio client. The figure asset package owns the vendored QuickJS engines shared by the Gio preview renderer and the daemon figure workers. The diagram theme package owns the four design palettes (`night`, `soft-night`, `day`, `soft-day`) and their normalization shared by diagram rendering consumers.

## Enforcement

`just lint` runs the `tui-imports-only-rpc`, `gui-imports`, and `diagram-boundary` rules in `.golangci.yml`. Those rules permit `github.com/gosuda/dalgona/internal/dal/document$` for terminal imports, `github.com/gosuda/dalgona/internal/fontfaces$` and `github.com/gosuda/dalgona/internal/figureassets$` for Gio imports, and `github.com/gosuda/dalgona/internal/dal/svgrender$` plus `github.com/gosuda/dalgona/internal/dal/diagramtheme$` for `internal/dal/diagram` imports. `go list -deps ./internal/dal/document ./internal/fontfaces ./internal/figureassets ./internal/dal/diagramtheme` MUST list no package under `internal/dalgona` or `internal/dal` except themselves.

## Rejected alternatives

- Duplicating embedded font files in `cmd/dal` and `cmd/dalgona-gui`. Duplicate assets diverged in licensing and digest checks.
- Letting Gio import `internal/dal/figure` to read fonts. That crossed the client boundary and pulled headless worker code into the desktop.
- Letting terminal code reconstruct typed documents from legacy strings. That forked source mapping and copy behavior.
