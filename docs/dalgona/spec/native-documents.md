# Native documents

## Status and scope

This document specifies required implementation work for the Go and Gio client.
It does not claim that these components exist or have passed their release gates.

The client MUST implement every component in this specification before its first complete desktop release.
An error presentation MUST NOT count as support for valid input within the declared grammar and limits.

Read this with [the client specification](native.md), [components](native-components.md), [platform integration](native-platform.md), and [verification](native-verification.md).
The [native client decision](../decisions/native-client.md) owns the process and language choice.

## D01. Choose the document and figure boundaries

The document package MUST keep text, structure, selection, and navigation in Go.
Gio MUST draw the interface and receive input.
The client MUST NOT create HTML, a WebView, a browser process, or a CSS layout engine for document presentation.

The implementation MUST use these boundaries:

| Owner | Required responsibility |
|---|---|
| `internal/dalgona/gui/document` | Apply typed snapshots and patches, shape text, map positions, manage selection, and emit Gio operations. |
| `internal/dalgona/gui/figure` | Supervise the renderer child for highlighting, image decoding, and clipboard image export, and draw topology display lists. |
| `internal/dal/figure` through `dalgona.figure.read` | Render agent document diagrams and math to PNG assets for the client. |
| `github.com/gosuda/marksani/math` | Parse and lay out math into glyphs, rules, and text runs, and write SVG and PNG exports for a laid-out formula. |
| `internal/dalgona/gui/terminal` | Maintain terminal cells, terminal selection, scrollback, and terminal input encoding. |
| `internal/dalgona/gui/platform` | Supply fonts, clipboard formats, native dialogs, accessibility, and window handles. |

The GUI MUST keep ordinary document layout in the GUI process. It MUST NOT compile agent document diagrams or math in the GUI process. The server MUST render those figures before the client draws them.

| Candidate | Consequence | Decision |
|---|---|---|
| Render agent figures in the GUI process | Diagram compilation would run beside the frame handler. | Rejected. |
| Request server PNG assets and draw them locally | The frame handler only decodes and paints bounded images. | Selected. |

The terminal diagram path already requests server figure assets. The client MUST NOT treat a context timeout as cancellation of diagram compilation it does not run.

## D02. Fix the dependency decisions

The implementation MUST reuse existing Go dependencies where their contracts fit.
An indirect dependency promoted to direct use MUST receive its own row in the [dependency decision](../../dal/decisions/dependencies.md).

| Function | Selected implementation | Required boundary |
|---|---|---|
| Markdown parsing | Server typed patches from `github.com/gosuda/marksani` at the pinned dialect revision | The client MUST consume typed blocks, spans, runs, and diagnostics without parsing Markdown. |
| Code highlighting | Existing `github.com/alecthomas/chroma/v3` | Consume token ranges directly. Do not create ANSI or HTML. |
| Text shaping | Gio text shaping and its compatible Go text dependencies | Keep one pinned font and shaping revision across document and figure work. |
| D2 | Server rendering behind `dalgona.figure.read` | The client MUST NOT compile D2 for agent documents. |
| Mermaid | Server rendering behind `dalgona.figure.read` | The client MUST NOT run Mermaid or QuickJS for agent documents. |
| Nomnoml | Server rendering behind `dalgona.figure.read` | The client MUST NOT run Nomnoml or QuickJS for agent documents. |
| Math | Released `github.com/gosuda/marksani/math` | The server MUST lay out agent document math. The client MAY lay out local non-replica math with the same package. |
| Static SVG | Server rendering behind `dalgona.figure.read` | The client MUST draw PNG assets for agent document SVG fences. |
| Terminal emulation | The owned VT processor in `internal/dalgona/vtstate` on the existing `github.com/charmbracelet/x/ansi` parser | Keep the processor outside the GUI package. Keep the `VTStateV1` checkpoint contract in D13. |

The GUI MUST NOT run QuickJS for agent documents. Model text MUST reach server-side renderers as typed block data. The client MUST expose no diagram filesystem, network, or module API. The distribution MUST require neither Node nor a JavaScript package manager.

The server figure service MUST pin its engine artifacts and record licenses and hashes in its own dependency records. The client MUST update its figure fixtures whenever a server engine pin changes.

## D03. Preserve document identity

Each committed document MUST carry endpoint, thread, turn, and item identifiers, a monotonic revision, and an immutable source identity.
Equal item identifiers from different turns or endpoints MUST identify different documents.
Draft documents MUST use a separate local identity until the server assigns their committed identity.
Each block MUST carry a stable identity, source span, semantic kind, and rendered text projection.
Every projected text range MUST map back to its source span.

Finished block keys MUST include their document identity, source span, kind, and source hash.
The growing tail MUST retain a provisional key until its block closes.
Publishing its final key MUST atomically remap selection, focus, scroll, and pending renderer references.

The model MUST distinguish paragraphs, headings, lists, quotations, code, tables, figures, math, notices, and diff sections.
It MUST retain links, emphasis, language tags, table alignment, list starts, and task states as typed data.
UI widgets MUST NOT own the authoritative document text.

Selection endpoints MUST use document identity, stable block identity, byte offset, and affinity.
Byte offsets MUST lie on valid UTF-8 boundaries.
User movement and deletion MUST respect extended grapheme clusters.
Mappings MUST distinguish UTF-8 bytes, Unicode scalars, grapheme boundaries, and UTF-16 code units.
The selected grapheme algorithm and checked conversions follow [Input text](../../dal/spec/input-text.md).
Display normalization, fallback glyphs, and escaped controls MUST NOT rewrite immutable source or become editing coordinates.
An appended combining mark, joiner, or regional indicator MUST trigger the boundary repair that the shared contract requires.

Append-only changes MUST preserve existing anchors outside required grapheme repair at the growing tail.
Repair at that tail MUST follow each anchor's affinity and MUST NOT select unrelated text.
A replacement MUST map surviving spans before publishing the new revision.
An anchor inside removed text MUST move to the nearest surviving boundary with its original affinity.
Selection repair MUST NOT select unrelated text.

Stale patch, highlighting, image, and figure results MUST be discarded by document revision and content key.
Results from another thread MUST never change the current document.

Status: `internal/dalgona/gui/document` converts server blocks into local blocks from snapshots and patches. A replica keeps generation, dialect revision, revision, through offset, and sealed and tail blocks. Source bytes for a replica stay on the server and are paged on demand. Tail blocks keep a provisional key until they close. Grapheme boundaries and unit conversions come from `internal/dal/textinput`. `LocalDraft` still serves local D2 labels that have no committed identity.

## D04. Render Markdown and GFM

The server parser MUST support CommonMark and the GFM features listed below. The native renderer MUST present the typed blocks that parser produces.

| Construct | Required behavior |
|---|---|
| Paragraphs and breaks | Preserve paragraph boundaries, hard breaks, soft breaks, escapes, entities, and inline code. |
| Headings | Keep all six source levels in the document model. Publish each heading to accessibility two levels below its source level, and use level six as the limit. Map the visual hierarchy through the shared design tokens. |
| Emphasis | Draw emphasis in semibold and strong emphasis in bold. Preserve selection and link ranges across both weights and strikethrough. |
| Code columns | Wide and fullwidth characters, including Hangul syllables, MUST occupy two monospace cells in code blocks, diffs, and inline code. |
| Lists | Support ordered starts, nested lists, loose lists, task states, and continuation paragraphs. |
| Quotations | Support nested quotations and their block children. |
| Rules | Render a semantic separator using the shared line role. |
| Links | Support explicit links, reference links, and GFM autolinks. |
| Tables | Preserve header cells, alignment, escaped pipes, inline content, and accessible row and column relationships. Accessible text and link bounds MUST stay inside the painted cell. Clipping MUST preserve the full selectable text. |
| Fences | Support backtick and tilde fences, language aliases, partial fences, and arbitrary literal content. |
| Raw HTML | Display literal source. Never execute or interpret it as interface markup. |
| Markdown images | Preserve the web rule `image: <alternative text>`. Do not fetch arbitrary image URLs. |
| Attachments | Render actual attached image bytes through D10. They are separate from Markdown image links. |

Task checkboxes in assistant text MUST remain read-only unless a separate documented action owns their mutation.
Link activation MUST require a user gesture.
Only `https`, `http`, and `mailto` links MAY reach the platform opener.
Malformed links MUST remain selectable text with a visible explanation when activated.

The server MUST invalidate affected blocks when a definition changes. The client MUST replace local blocks only from a newer server patch. It MUST NOT assume that only the last paragraph can change.

An open diagram fence MUST show its growing source immediately. A closed diagram block MUST show its source until the server PNG arrives. A failed or pending figure MUST NOT erase the last valid rendered revision.

A server update is a snapshot or a patch carrying base, revision, and through offset. The client MUST apply patches in the frame without a parse worker. Each patch MUST carry generation, dialect revision, revision, and through offset. The client MUST install a result only when generation and dialect match. It MUST drop a result with a different generation or dialect. The client MUST drop a patch whose base is not the installed revision. It MUST request a fresh snapshot after dropping such a patch. During a patch, the transcript MUST show the last installed revision. If no revision is installed, the transcript MUST show plain rows with the status "Formatting…". Selection and scroll anchor MUST stay on the same source bytes when a patch replaces rows.
Snapshot paging and live patch fragment assembly MUST use independent assembler state.

Status: `internal/dalgona/gui/document` builds replica blocks from `marksani` blocks in snapshots and patches. It does not parse Markdown in the GUI process. Local code, notice, and patch documents still build blocks in the GUI process. Typed replica documents change only through server patches and reject local appends and replacements. Local documents keep the 32 nesting and 64 KiB row limits in `limits.go`. Content above a limit shows as literal source with a diagnostic. `NewReplica` installs a snapshot or patch as one revision in the frame.

## D05. Implement real text selection

The transcript MUST provide one document selection across paragraph, list, table, code, diff, and figure boundaries.
Independent `widget.Selectable` instances MUST NOT define the complete selection model.
Gio's [`Selectable.SetText`](https://pkg.go.dev/gioui.org/widget#Selectable.SetText) clears its selection when text changes.
The document model MUST preserve selection independently during streaming.

The user MUST be able to select with dragging, Shift-click, keyboard extension, word movement, line movement, and document movement.
Double-click MUST select a word.
Triple-click MUST select the visual line.
Dragging outside the viewport MUST scroll at a bounded speed without losing the anchor.

Hit testing MUST use shaped glyph clusters and line geometry.
Its result MUST resolve to a source grapheme boundary with explicit affinity under the shared input contract.
It MUST handle ligatures, combining marks, Hangul, emoji sequences, bidirectional text, tabs, and proportional fonts.
The renderer MUST NOT estimate hit positions from byte count or average glyph width.

Clipped text in a table cell MUST NOT intercept hits on visible text in a neighboring cell.
Each cell's caret positions and selection highlights MUST stay within its column.
Clipped text MUST remain selectable.
A table column MUST keep at least `tableMinColWidth`.
A table too wide for its block at those minimum widths MUST keep its measured column widths and scroll sideways inside its block.
Sideways scrolling MUST NOT move the transcript.
The pointer and the caret MUST be able to bring every cell into view.
Cells outside the visible strip MUST stay in the accessibility tree and in selection order.
One frame MUST paint only the cells that intersect the visible strip.

The copy command MUST produce the document's plain text projection.
It MUST omit decorative bullets, line numbers, nontext interface controls, and diff gutters.
Unicode formatting scalars inside selected source MUST remain intact under the shared input contract.
Code copying MUST preserve source whitespace and source line endings.
Table copying MUST use tab-separated cells and newline-separated rows.
Figure copying within a mixed selection MUST use its caption followed by its source.
Math copying within a mixed selection MUST use its original TeX source.

Generated paragraph, list, and table separators MUST use LF in the plain-text projection.
Copy code, Copy patch, Copy Markdown, and source exports MUST preserve their original source line endings.
Only the operating-system clipboard format adapter MAY perform required native line-ending conversion.
That conversion MUST NOT modify stored source or exported files.

Each code block MUST also expose Copy code.
Each document MUST expose Copy Markdown and Save Markdown through its action menu.
Each diff MUST expose Copy patch separately from copying selected source lines.
The clipboard adapter MUST write text only after the complete requested content has been obtained.
It MUST never silently copy only the currently mounted rows.

Selection MUST survive new output, syntax highlighting, theme changes, font loading, window resizing, and virtualization.
Find MUST search the complete selected document scope, including unloaded pages.
It MUST identify the scope and result count before moving focus to a match.
In Full text, Find MUST locate a match by its original byte offset even after the viewer releases earlier lines of raw text.
If the viewer discards part of a line containing the match, it MUST reload the match without splitting a UTF-8 character.

Status: `internal/dalgona/gui/document` implements one selection across blocks and documents with grapheme, word, and block movement.
Copy uses the plain text projection. For local documents, `Markdown` returns the exact source slice.
Copy and Find page unloaded documents and return an error instead of partial text.
`internal/dalgona/gui/transcript` binds Find in the Full text viewer and in the thread transcript.
The viewer shows the match count and the section count.
In the thread transcript, Ctrl+F opens a find field. `Scope.Find` searches every document of the thread scope.
Enter in the field selects the next match after the selection and wraps to the first match.
Find MUST open every fold enclosing a match before scrolling the transcript to show it.
The status line and an announcement give the match number, the match count, and the item count before the selection moves.
The status line also gives the count of items that the transcript holds only in part.
It tells the user to open Full text to search those items.
Escape closes the field and returns the focus to the transcript.
Copy is limited to 32 MiB.
A `gui` build shapes rows with Gio. It breaks lines only where the Gio shaper's UAX 14 line breaking allows. It uses each style's own glyph advances.
Run direction comes from one shaper pass over the whole row, so the visual order follows the shaper's bidirectional runs across style boundaries.
The shaper reorders whole runs. A number inside right-to-left text in a left-to-right paragraph keeps the paragraph order instead of the UAX 9 level 2 order.
Hit testing, carets with affinity, and selection highlights follow the shaped visual lines.
An inline formula reserves the box that `Typography.Inline` measures, and it breaks, hits, moves, and copies as one unit.
`Viewport.LineUp` and `Viewport.LineDown` move by visual line and keep the horizontal goal across rows and documents.
`Viewport.LineStart` and `Viewport.LineEnd` stop at the visual line edges, and `Document.LineSelection` selects the visual line for a triple-click.
`CopyText`, `CopyMarkdown`, and `CopySource` obtain the complete content before they write it through the platform clipboard adapter, which refuses NUL and text above 32 MiB.
A copy that holds NUL writes nothing and reports `disallowed_control`, on every platform.
Save Markdown keeps every byte of that source.

## D06. Virtualize documents without losing position

The client MUST virtualize blocks, code lines, diff lines, and large table rows.
One large message MUST NOT become one indivisible list item.
The height index MUST support locating a block by document offset and updating its measured height.

Gio's [`layout.List`](https://pkg.go.dev/gioui.org/layout#List) supplies visible-child layout.
The document package MUST additionally own stable anchors, nested block virtualization, and the text caches.
It MUST lay out the visible region plus at most one viewport of overscan in each direction.

The scroll anchor MUST identify the first visible text boundary and its vertical displacement.
Reflow MUST restore that anchor before publishing the next frame.
Deferred font, figure, and image results MUST preserve the reader's anchor within one logical pixel.
An explicit jump or selection movement MAY change it.

Following output MUST use the web contract's 32-pixel threshold, expressed in logical pixels.
New output MUST NOT count as a user scroll away from the end.
Jump to latest MUST preserve its new-item count and keyboard behavior from the [component specification](native-components.md).

Cache keys MUST include source revision, width, scale, font digest, shaping version, and relevant theme roles.
Color-only changes MUST reuse geometry where the geometry is unchanged.
Eviction MUST discard derived data before authoritative source.
Source pages MUST remain recoverable through the client protocol.
A suspended review MUST count its retained pages and field buffers against the same window limits as the active reader.
Reclaiming those pages MUST preserve the source identity, selection, search and reading position for Back. Suspending a review MUST cancel pending code highlights. Back MUST load older history until it finds the source turn or exhausts history. If loading fails, the review MUST close so the user can recover in the transcript.

| Cache or bound | Required ceiling |
|---|---|
| Resident document source pages | 32 MiB per window |
| Shaped text and geometry | 64 MiB per window |
| Decoded CPU pixels | One shared 64 MiB application LRU for all windows, figures, images, glyph tiles, and thumbnails |
| Figure GPU textures | 64 MiB per window |
| Pending figure jobs | Eight per application, including the running job |

Selection, Find, and export MUST page source as needed.
Selection copy MUST gather network-backed source outside input and frame handlers with cancellation.
It MUST write the clipboard on the GUI loop only after the complete requested content arrives.
They MUST report cancellation and source retrieval failures without truncating successful-looking output.
A selection across rows MUST include each row's complete selected text projection, including nonresident prefixes.
A complete cached tail MUST NOT stand in for a complete source.
Copy MUST read cold rows through their captured source references without loading the whole selection into the pane cache.
A cold structured row MUST reserve its source and projection backings against the same window budget.
Its raw source MUST NOT exceed 8 MiB, and occupied leases MAY reduce that limit.
A source-budget failure MUST leave the clipboard unchanged.
Structured formatting MUST check its expanded extent and reserve all retained source backings before creating the expanded output.
It MUST reserve five times the formatted extent against the window budget.
The five backings cover the formatter buffer with its spare quarter, the formatted string, the combined row and the document source.
This requirement MUST apply to visible rows, cold selection copies, and Full text.
The view MUST show a projection-budget failure without offering a daemon read retry.
An independent action with complete captured raw source MUST remain available when only its formatted projection fails.
Windows MUST share immutable pixel allocations through the application LRU rather than copy them into separate caches.
Full-image previews MUST use bounded viewport tiles and release obsolete tiles before admitting replacements.
These ceilings are design limits, not measured performance claims.

The user MUST be able to fold a code block of ten or more lines. The user MUST be able to fold a diff file section of more than one line and a top-level quotation. When a quotation starts with a foldable code block, the quotation and code block MUST have separate fold controls.
A folded block MUST show one header row.
The header row MUST show the first row of the block and the count of hidden rows.
The header row MUST give the user an action to expand the block.
The document scope MUST keep the fold state, and the fold MUST stay when rows are added to or removed from the transcript.
A fold MUST follow its block key when a stream closes the block.
A fold toggle MUST keep the reader's anchor.
If the anchor is in the folded rows, the anchor MUST move to the header row at or below the top of the viewport.
Line movement MUST skip folded rows and MUST go from the header row to the first row after the fold.
Copy, Find, and export MUST use the full source of a folded block.

Status: `internal/dalgona/gui/document` implements the height index, the overscan window, the scroll anchor, following, and a geometry cache with a byte budget.
The anchor keeps its source position when content arrives above it.
Only `gui` code measures real row heights.
Each geometry key holds the shaping version, the font digest, and the inline formula boxes in separate fields.
The font digest is the SHA-256 of `internal/fontfaces/fontfaces/SHA256SUMS`, and `platform.FacesDigest` returns it.
Code blocks of ten or more lines, diff file sections with more than one line, and top-level quotations fold to one header row.
Toggling a fold keeps the reader's anchor, and an anchor inside the fold moves to the fold header at or below the viewport top.
Folds follow their block keys when a stream closes, and line movement skips folded rows.
`figure.Hub` charges the raster tiles of each figure result to the shared pixel ledger.
When the ledger evicts a result, the hub drops it, and each transcript drops the canvas of that result.
Each transcript keeps at most 64 MiB of figure tiles on its canvases. It drops the least recently seen canvas first.

## D07. Draw code and diffs

The highlighter MUST support every language and alias registered by the [web renderer](../../../web/src/lib/components/DocumentView.svelte).
That baseline includes Bash, CSS, diff, Dockerfile, Go, INI, JavaScript, JSON, Markdown, Python, Rust, SQL, TypeScript, XML, and YAML.
Aliases MUST include `sh`, `shell`, `toml`, `html`, `ts`, and `js`.
Unknown languages MUST render faithful plain code with their language label.

Highlighting MUST emit typed source ranges.
Every token MUST preserve its original bytes.
Concatenating token source ranges MUST reproduce the input exactly.
Token colors MUST map to registered design roles.
The implementation MUST add no unregistered syntax palette.

Large blocks MUST show text before highlighting finishes.
Highlighting MUST run outside the frame handler with cancellation and revision checks.
Its hard deadline MUST use the renderer child rather than abandon an uninterruptible lexer goroutine.
A lexer exceeding its budget MUST leave complete plain code and a named highlighting error.
It MUST NOT block scrolling or omit source lines.

Diff presentation MUST preserve file names, operation kind, hunk headers, old and new line numbers, and changed text.
It MUST distinguish add, delete, modify, rename, binary, missing blob, and omitted diff states.
The client MUST preserve `diffOmitted` from the [protocol](../../dal/spec/protocol.md).
An omitted diff MUST never appear as an empty change.

Unified view is the default.
Side-by-side view MUST align corresponding hunks and retain independent horizontal positions.
Both views MUST provide file navigation, hunk navigation, selection, Copy patch, and Open file.
Opening a remote file MUST use the daemon's file contract rather than a matching local pathname.
An approval decision MUST answer its corresponding pending server request through the approval component.
Reading a review result MUST not create an approval request or imply approval.
Expanding or copying a diff MUST never approve an edit.

Status: `internal/dalgona/gui/document` splits a patch into one block per file section.
A section starts at a `diff` command or `diff --git` header, a unified `---` header, or a standalone `Binary files` line.
The splitter counts hunk lines, so a changed line that starts with `---` or `+++` stays inside its hunk.
`internal/dalgona/gui/document` renders bordered, column-aligned Markdown tables, distinct H1 through H4 heading sizes from registered tokens, and unwrapped code rows.
`internal/dalgona/gui/transcript` frames code blocks in `chrome.PaintCard` with a language label header and Copy and Save actions on the right.
Activating Copy confirms with Copied for 1.5 seconds via a one-shot deadline, and wide code blocks scroll horizontally.
Scrolling past the widest measured code line MUST NOT shrink the block’s horizontal range.
Appending lines to an open fence MUST preserve the horizontal position when the widest line stays unchanged.
Replacing other lines in the same code block MUST also preserve that position.
The scrollbar MUST stay in place on an idle redraw and disappear when the replacement code fits.
A table that cannot fit at its minimum column widths keeps its measured widths and scrolls horizontally, with its scrollbar under the last row.
`internal/dalgona/gui/transcript` and `internal/dalgona/gui/panel` render one-line adaptive AST diff headers when `astSummary` arrives.
Raw hunks collapse only when `CollapseBody` is set, changed lines exceed 24, and a structural symbol delta exists.
Edits of 24 lines or fewer and zero-symbol-delta edits stay expanded verbatim.

## D08. Render diagrams and static SVG

The client MUST present Mermaid, D2, nomnoml, and SVG fences as native figures.
The language label, source inspector, Copy source, Copy image, Save SVG, Save PNG, zoom, and fit controls MUST remain available.
These actions MUST have keyboard and accessibility equivalents.

Accepted Mermaid families MUST include flowchart, state, sequence, class, entity relationship, and XY chart. The client MUST not describe that dialect as the entire Mermaid language. Each accepted family MUST have conformance fixtures covering nesting, labels, directions, edges, and theme changes.

D2 blocks MUST receive server PNG assets through `dalgona.figure.read`. Nomnoml and SVG blocks MUST use the same request path. The client MUST NOT resolve external files or URLs for a figure block. A server failure MUST show its reason and intact source in the client.

The client MUST request each figure by thread, item, generation, dialect revision, and block identity. It MUST NOT dispatch a provisional block or a block without an identity. The result MUST carry PNG bytes, width, height, baseline, and accessible text. The client MUST decode the PNG before admitting it to the figure cache. It MUST reject a side above 16,384 pixels or above 64 million pixels total. A rejected or failed asset MUST leave visible source with Retry.
The interface chrome MUST continue to obey the design system's prohibition on gradients.

Server figure rendering MUST measure each label with the face that draws it. Prose uses Hanken Grotesk, code uses Source Code Pro, and Hangul in both uses Pretendard. The measured width of a label MUST equal its drawn width within 0.5 px. All supported diagrams MUST fit their declared bounds without losing labels, edges, or arrowheads.

Source inspection MUST remain a secondary view of a successfully rendered figure.
A figure awaiting its server asset MUST reserve vertical height and suppress raw source rows until rendering completes, fails, or the user opens source view.
A failure MUST show its cause, source location when known, Retry, and intact source.
Retry MUST request the asset again without restarting the daemon.

Status: transcript figure blocks fetch PNG assets through `dalgona.figure.read` by block identity. The client does not compile D2, Mermaid, nomnoml, or SVG for agent documents. It does not run QuickJS for agent document figures. Math blocks with a block identity take the same PNG path with kind `math`. SVG fences take the same path with kind `svg`. A math block without an identity can fall back to local `marksani/math` layout. `internal/dalgona/gui/transcript` reserves vertical height while a figure asset loads and retains prior height across re-renders. For SVG blocks it reserves height from width, height, or viewBox in the source. `internal/dalgona/gui/transcript` gives each figure a language label and the Copy image, Zoom in, Zoom out, and Fit buttons. Copy image sends the server PNG bytes through the clipboard image job of the renderer child. A PNG of more than 5 MiB fails with a visible notice. Each Zoom in step doubles the figure scale, to at most eight times the fitted scale. A figure wider than its column gets the Pan left and Pan right buttons.
`figure.TopologyViewer` compiles D2 topology graphs with registered theme roles and decodes SVG via `internal/dal/svgrender`. `internal/dal/svgrender` also decodes server figure SVG behind `dalgona.figure.read`.
It supports 2D drag panning, wheel zooming, and zero idle frames, with a Unicode lane-tree fallback below 480 dp.

## D09. Render mathematical notation

The client MUST support inline `\(...\)` and display `\[...\]` math.
It MUST also support `$...$` and `$$...$$` outside literal code.
A single-dollar opener MUST have non-whitespace content immediately after it.
A single-dollar closer MUST follow non-whitespace content and MUST NOT precede a decimal digit.
Escaped dollar signs MUST remain literal.
Delimiter parsing MUST preserve source spans and MUST not reinterpret code fences.

The following grammar defines required support:

| Group | Required constructs |
|---|---|
| Atoms | Numbers, Latin and Greek identifiers, common Unicode math symbols, grouped expressions, and escaped punctuation. |
| Scripts | Superscripts, subscripts, nested scripts, primes, operator limits, and display or inline style. |
| Fractions | `frac`, `dfrac`, `tfrac`, `binom`, and continued nested fractions. |
| Roots and fences | `sqrt`, optional root indices, `left`, `right`, `middle`, and sized delimiters. |
| Operators | `sum`, `prod`, `coprod`, `int`, `iint`, `iiint`, `oint`, `lim`, `sup`, `inf`, `max`, `min`, `operatorname`, relations, arrows, and set operators. |
| Decoration | Accents, vectors, overlines, underlines, wide hats, tildes, overbraces, and underbraces. |
| Text and alphabets | `text`, `mathrm`, `mathbf`, `mathit`, `mathsf`, `mathtt`, `mathbb`, and `mathcal`. |
| Arrays | `matrix`, `pmatrix`, `bmatrix`, `Bmatrix`, `vmatrix`, `Vmatrix`, `smallmatrix`, and `array`. |
| Alignment | `aligned`, `alignedat`, `gathered`, `cases`, `align`, `align*`, `gather`, `gather*`, `equation`, and `equation*`. |
| Labels and spacing | `tag`, `tag*`, row breaks, alignment markers, `quad`, `qquad`, `enspace`, thin spaces, negative thin spaces, and explicit bounded spacing. |

Named functions MUST include `sin`, `cos`, `tan`, `cot`, `sec`, `csc`, their hyperbolic forms, `log`, `ln`, `exp`, `det`, `gcd`, and `Pr`.
Greek commands MUST include every lowercase Greek letter and each distinct uppercase Greek math symbol.
Relations MUST include equality, inequality, approximation, ordering, membership, subset, superset, and equivalence commands.
Arrows MUST include left, right, bidirectional, double, mapping, and their long forms.
Set operators MUST include union, intersection, difference, empty set, conjunction, disjunction, and quantifiers.
Each command in these groups MUST have an explicit parser entry and a conformance fixture.
Unknown commands MUST identify their name and location without swallowing surrounding source.

Server rendering MUST use the released `github.com/gosuda/marksani/math` parser and layout.
That package MUST implement font metrics from the [OpenType MATH table](https://learn.microsoft.com/en-us/typography/opentype/spec/math).
Fractions, scripts, radicals, large operators, accents, and stretchable delimiters MUST use those metrics.
Arbitrary glyph scaling MUST NOT replace delimiter assemblies or math-axis placement.

The distribution MUST bundle a licensed math font and its exact digest.
STIX Two Math is the selected face.
Text inside mathematics MUST use the document's matching text face and Hangul fallback.
The layout MUST preserve baseline, ascent, descent, and inline spacing.
Wide display formulas MUST scroll within their figure without widening the whole document.

Alignment environments MUST have explicit row, column, and equation-tag layout.
Missing behavior in a reused parser or font library MUST be implemented by the math owner before release.
File access, package loading, shell escapes, global macros, and arbitrary TeX programs MUST be rejected.
Formula-local definitions MUST also be rejected in this grammar.
Automatic equation numbering MUST not infer document-wide state.
Explicit tags MUST be preserved, and untagged equations MUST remain unnumbered.

Copy TeX MUST return the original formula.
Save SVG and Save PNG MUST export the rendered formula.
Accessibility MUST expose a formula role, source, and a navigable semantic expression.
Source inspection alone MUST NOT satisfy the math accessibility gate.

Status: agent document math blocks with a block identity fetch server PNG assets through `dalgona.figure.read`. `github.com/gosuda/marksani/math` parses this grammar into an owned semantic tree with source spans.
It enforces the formula source, nesting, node, and array bounds in D11.
It reports each refusal with its source span.
It reads the OpenType MATH table itself.
The layout puts fractions, scripts, primes, operator limits, radicals, accents, braces, stretchy delimiters, arrays, alignment environments, and tags into positioned glyphs, rules, and text runs.
A `gui` build draws these items from the glyph outlines of the math font and the document text face.
`internal/fontfaces/fontfaces` embeds STIX Two Math 2.13 b171. `internal/fontfaces` returns it through `MathFontData` only after a pinned SHA-256 check.
The caller passes those bytes to `ParseFont`. The caller passes Hanken Grotesk with the Pretendard fallback from `MathTextFaceData` to `NewTextFont` for text runs and missing math glyphs.
The math package does not import the platform package.
Script and scriptscript glyphs take the `ssty` alternates of the `math` script, or of the `DFLT` script when `math` has none.
An accent over a base taller than `FlattenedAccentBaseHeight` takes its `flac` form, and a wide accent keeps its size variants.
MATH device tables adjust constants, italic corrections, accent attachments, kerns, and assembly italic corrections at the rendered pixel size. A malformed device table adds nothing.
Copy TeX copies `Formula.Source`, the exact formula source, through the caller's clipboard path.
`Layout.WriteSVG` writes each glyph outline once and places each use of it, with rules and text runs as paths.
`Layout.WritePNG` rasterizes the same outlines at the chosen scale in bands of 256 rows and tiles of 256 columns.
It refuses more than 32 million pixels or 256 MiB of encoded output.
`internal/dalgona/gui/transcript` clips a display formula to its column.
A display formula wider than its column gets the Pan left formula and Pan right formula buttons.
`Layout.Expression` returns math-owned nodes in reading order, each after its parent, for the caller to map into the platform semantic model.
Each node names its role, speaks its subtree, carries its source text, and has its bounds in layout pixels.
Server `marksani` blocks carry formula source spans for `$`, `$$`, `\(`, and `\[` forms.

## D10. Handle image attachments

The client MUST accept file selection, file drop, and clipboard image input through the [platform adapters](native-platform.md).
It MUST preserve the current limits of ten images and five MiB per encoded image.
Accepted wire formats remain PNG, JPEG, and GIF.
The aggregate image-file bytes MUST not exceed ten MiB after base64 decoding.
This aggregate counts compressed file bytes, not decoded pixels.
The complete message input array MUST remain within the current fifteen MiB JSON limit.

The client MUST inspect magic bytes and decode headers before allocating pixel storage.
Filename extensions and declared MIME types MUST NOT establish the format.
Each decoded image MUST contain at most 32 million pixels and at most 128 MiB of pixel data.
Neither dimension MAY exceed 16,384 pixels.
Dimensions, row strides, frame counts, and allocation arithmetic MUST be checked before decoding.
The renderer child MAY hold that bounded decoded image within its own process-memory limit.
The parent MUST never allocate a matching full-image buffer merely to receive it.
It MUST receive viewport tiles or downsampled previews through reply frames of at most one MiB.

Clipboard-only platform formats MUST be converted into PNG before they enter the attachment model.
The converted bytes MUST meet the same encoded-size limit.
Attachments MUST retain their original accepted wire bytes for submission.
Thumbnail generation MUST not silently replace those bytes with a lower-quality image.

The attachment component MUST show name, format, byte size, thumbnail, preview, and remove actions.
GIF previews MUST use the first frame by default and preserve the original GIF for submission.
Preview MUST respect orientation and color metadata supported by the decoder.
Full-size viewing MUST decode only the active image and release it when the viewer closes.
The parent MUST admit its tiles through the shared 64 MiB pixel LRU.
Pan and zoom MUST request replacement tiles without duplicating the full image.

The client MUST reject image input when the model has no image capability.
An unreadable, oversized, or invalid image MUST leave the existing draft and attachments unchanged.
Adding several files MUST report individual failures without losing accepted files.
A send failure MUST preserve every attachment for an explicit retry.

Images restored from conversation history MUST use the authorized image-read method in [native protocol](native-protocol.md).
Their identity MUST include endpoint, thread, turn, item, image index, and content digest.
The client MUST verify the complete received digest before presenting decoded pixels.
It MUST not reinterpret a remote path or `dalgona-blob:` value as permission to read a local file.
Historic images MUST remain viewable after the selected model changes or the original local file disappears.
Copy image and Save image MUST work from authorized stored bytes without changing the conversation.

Image decoding MUST use the renderer child and the D11 deadlines.
No image decoder MAY block the frame handler.
Screen readers MUST receive meaningful names, dimensions, attachment order, and control labels.

Status: `internal/dalgona/gui/figure` finds the image format from magic bytes and reads PNG, JPEG, GIF, and WebP headers.
WebP clipboard and file inputs convert to PNG through `figure.ConvertWebPToPNG` before entering attachment chips under the same byte limits.
It applies the size, side, pixel, and pixel-byte limits before a decoder allocates pixels.
The renderer child decodes the first frame, applies the EXIF orientation, and returns preview tiles.
The `Supervisor` admits every received preview tile into its `PixelCache`. The `PixelCache` is a 64 MiB least-recently-used cache. It is keyed by the image SHA-256 digest, the preview side, and the tile origin.
An image outcome carries only that key. `Release` drops the tiles of an image when its viewer closes.
The Files panel in `internal/dalgona/gui/manage` reads only the header of an image file in the GUI process.
It sends the file bytes to the renderer child, as the attachment previews do, and it draws the returned tiles.
The panel reads at most 5 MiB of an image file.
An image above a pixel limit shows the limit and the Export file action, and the panel does not start a decode.
The full-size view in `internal/dalgona/gui/transcript` has the Zoom in, Zoom out, Fit, Pan left, and Pan right buttons.
Each Zoom in step doubles the preview side, to at most 2,048 pixels and the source size.
A zoom change releases the tiles of the old preview before it requests the new preview.
Pan moves the view inside the admitted preview and requests no tiles.

## D11. Bound renderer execution

The GUI executable MUST provide a private renderer-child entry point.
The parent MUST launch it before any GUI, daemon, or credential initialization occurs in the child.
Invocation without valid inherited worker pipes MUST fail before that initialization.
The child serves highlighting, image decoding, and clipboard image export in the GUI. It MUST NOT render agent document diagrams or math.
The child MUST receive framed requests over inherited pipes and return framed typed results.
It MUST receive no daemon credentials, journal handles, terminal descriptors, or environment secrets.
On Unix, the parent MUST mark each other open descriptor close-on-exec before it starts the child, so that the child holds only its three pipes.

The worker protocol MUST use a four-byte little-endian frame length followed by a typed envelope and an optional binary payload.
The envelope MUST use the repository's JSON codec and contain its own bounded byte length.
An envelope MUST contain at most 4,096 bytes.
Binary pixels and source bytes MUST not be base64-encoded inside this private protocol.

| Message | Required fields and meaning |
|---|---|
| `launch` | Protocol version and a random launch nonce. The parent sends this frame first on the request pipe. |
| `hello` | Protocol version, engine-manifest digest, font-manifest digest, and the launch nonce from the `launch` frame. |
| `render` | Job ID, document identity, revision, content key, kind, source length, theme roles, scale, viewport, and deadline. |
| `image` | Job ID, content key, validated format, encoded byte length, requested viewport, and requested scale. |
| `highlight` | Job ID, document identity, revision, language, source length, and content key. |
| `result` | Job ID, content key, result kind, byte budget, bounds, semantic counts, and known totals when available. |
| `chunk` | Job ID, zero-based chunk number, payload length, pixel format or display-list kind, and tile bounds when applicable. |
| `complete` | Job ID, total chunk count, total byte count, and digest of the ordered result bytes. |
| `error` | Job ID, typed failure code, bounded message, and optional source span. |

Request and result payload lengths MUST be checked before allocation or reading.
Highlight token ranges and image tiles MUST travel in typed result chunks, not the bounded envelope.
Their bytes count toward the serialized result limit and final digest.
Highlight and image results MUST preserve every token and tile within that result budget.
The parent MUST compare the hello manifests with its own embedded manifests before dispatch.
A version, manifest, or nonce mismatch MUST terminate the child.
The nonce detects a mismatched channel and MUST not be described as a process sandbox.

The parent MUST commit a result only after its completion totals and digest have been verified.
It MUST reject duplicate, missing, reordered, overlapping, and out-of-bounds chunks.
Partially received data MUST remain invisible and be released after cancellation.
Streaming exports MAY write verified chunks to their temporary file before completion.
They MUST enforce the declared byte budget and rename only after completion verifies the final totals and digest.
Error codes MUST distinguish invalid input, forbidden resource, limit exceeded, timeout, cancellation, engine failure, and protocol failure.

The parent MUST validate response length before allocation.
It MUST validate the content key, job identifier, dimensions, finite coordinates, operation counts, and font identifiers before accepting a result.
The display-list decoder MUST reject noncanonical encodings, including overlong variable-length integers and italic flags other than zero or one.
A malformed result MUST terminate the child and become a visible rendering failure.

| Resource | Required bound |
|---|---|
| Active renderer children | One per GUI process |
| Diagram, SVG, or math source | 64 KiB per figure |
| Code-highlighting source | Four MiB per job |
| Diagram graph | 1,000 nodes and 2,000 edges |
| Formula nesting | 64 levels |
| Formula nodes | 10,000 nodes |
| Formula arrays | 256 rows, 256 columns, and 4,096 cells |
| SVG nesting | 64 levels |
| Expanded SVG elements | 50,000 elements |
| Display-list operations | 200,000 operations |
| Serialized display-list result | 16 MiB in bounded chunks |
| Pixel reply frame | One MiB including its framing metadata |
| One raster tile | 256 by 256 pixels and 256 KiB |
| Raster figure export | 32 million pixels and 256 MiB of streamed encoded output |
| QuickJS heap | 128 MiB |
| QuickJS call depth | 2,048 VM stack slots |
| Renderer handshake | 60 seconds after each child start |
| Script engine warm-up | 60 seconds, once for each script engine in each child |
| Render deadline | Two seconds from dispatch |
| Parent termination allowance | 250 milliseconds after the deadline |
| Child resident-memory stop threshold | 512 MiB, sampled at least every 50 milliseconds |
| Automatic restart | One restart after a child failure, with no automatic replay of the failed input |

The memory threshold is a termination trigger, not a promise that transient allocation cannot exceed it.
The parent MUST additionally enforce exact input, output, pixel, and geometry bounds.
Larger pixel results MUST use bounded tile frames without exceeding the shared CPU pixel cache.
Platform process limits MAY strengthen these bounds.
They MUST NOT be described as an operating-system sandbox.

The parent MUST terminate and reap the child after a deadline or resource breach.
Cancellation MUST terminate a running job when its engine cannot stop cooperatively.
A pending obsolete job MUST be discarded without launching it.
A saturated figure request MUST preserve visible source and display `Waiting to render`.
Visible jobs MUST take priority over overscan jobs.

Failed input MUST not trigger a restart loop.
The user MAY retry that figure once after changing the source or explicitly choosing Retry.
Three child failures within sixty seconds MUST pause automatic rendering and show Resume rendering.
Text, input, approvals, and terminal operation MUST remain available during this state.

Status: `internal/dalgona/gui/figure` supplies the private renderer child as `ServeChild` behind `ChildArgument`.
The parent is `Supervisor`.
It checks the frames, the nonce, the manifests, the chunk digests, and each result.
It stops the child at the deadline, keeps one queue of eight jobs, and pauses after three failures.
It permits one retry of failed input.
Agent document figures bypass the child queue and fetch `dalgona.figure.read` assets. A pending server asset shows a rendering placeholder above its source. The transcript marks a code-highlighting request as visible only when its row is in the viewport. The queue sends a visible job before an earlier overscan job. The transcript fetches a math PNG asset for a typed math block. It lays out math locally only for a block without a server identity. The `marksani/math` bounds limit that local fallback work. The child loads a script engine on the first render job of that kind. A warm-up request loads the engine and excludes that time from the job deadline.

## D12. Export complete content

Save Markdown MUST export the selected document scope with original fences and attachment references.
Save source MUST export the exact selected code, diagram, or formula source.
Save SVG MUST export a normalized static figure with embedded font outlines or complete portable glyph definitions.
Save PNG MUST use the same figure geometry at the user-selected scale within D11 bounds.
The save dialog MUST offer one scale choice for Save PNG, and the choice MUST default to the display density.
The figure action row MUST NOT get a scale control.
Image export MUST stream encoded bytes or tile rows through bounded buffers.
It MUST not stitch a full 128 MiB image inside the GUI process.
Supported full-size images MUST remain exportable despite the smaller presentation cache.

Every export MUST identify its scope and destination before writing.
The save dialog owns overwrite confirmation.
The writer MUST finish a temporary sibling file before replacing the destination.
Cancellation or failure MUST preserve an existing destination.
An export MUST report a failed source page or figure rather than silently omitting it.

The client MUST never open a network URL merely to complete an export.
Exported metadata MUST omit local credentials, private worker paths, and unrelated thread content.

Status: `internal/dalgona/gui/document` streams Save Markdown from loaded and paged source.
`SaveFile` writes, syncs, and closes a temporary sibling file before it replaces the destination, and then it syncs the destination folder outside Windows.
It keeps the old destination when an export fails or stops before the replacement.
A failed folder sync after the replacement returns an error that says the destination already holds the new content.
`WriteSource` writes the exact code, diagram, or formula source.
Save PNG for a typed figure or formula fetches a fresh server PNG asset at the chosen scale. Save SVG remains available only on the local math layout path.
Save PNG sends a Scale choice with the save dialog request. The options are 1×, 2×, 3×, 4×, and the display density, and the display density is the default.
The status line gives the scale of the saved file.
The Save source button of a figure or a display formula in `internal/dalgona/gui/transcript` saves the `WriteSource` bytes through the save dialog.
Each code block has a Save source button beside Copy code.
That button saves the same source that Copy code copies, without the clipboard size limit.

## D13. Distinguish terminal state from command logs

At every verbosity, [command records](native-components.md#c38-command-row) and [tool records](native-components.md#c39-tool-row) MUST start collapsed.
They MUST hide output bodies and structured tool arguments until explicit disclosure.
A failed record MUST retain its state and compact diagnostic without opening an output tail.
Details MUST disclose only the selected call at the chosen verbosity.
[Open full text](native-components.md#c19-full-output-review) MUST recover the complete selected non-private row, including spilled output.
Private `ask` content MUST stay out of generic documents, Find, and Full text.

Explicit command disclosure MUST render recorded command output as document content.
That output MUST NOT accept terminal input or claim an interactive session.
The current `command/exec` protocol explicitly lacks TTY, input streaming, and resize support.

Recorded command output and recorded tool output MUST follow these safe text rules.
The document layer MUST show the recorded bytes as literal text.
It MUST NOT interpret an escape sequence, a control sequence, or an operating-system command sequence.
LF, CRLF, and TAB are the only control characters that change the layout of this text.
A recorded sequence MUST NOT write to the clipboard, open a link, move a cursor, or change a color.
Copy code MUST keep the recorded control bytes.

The Terminal component MUST use the real PTY contract in [native protocol](native-protocol.md).
It MUST maintain terminal state from ordered byte output and resize records through the selected VT emulator.
It MUST never flatten that output into append-only paragraphs before parsing terminal controls.
Resize records MUST take effect at their declared byte offsets and ordinals for writer and read-only views alike.
Checkpoints MUST restore both the byte and resize cursors. A resize reply MUST NOT bypass unread output.
An attached reader MUST refresh a lost replay position through `dalgona/terminal/checkpoint/open` while retaining its attachment identity.

The terminal MUST support cursor movement, screen erase, alternate screen, scroll regions, attributes, Unicode cells, and terminal replies.
It MUST support bracketed paste, application cursor keys, mouse reporting, focus reporting, and resize.
User input MUST travel through the authenticated session owner and its writer lease.
The daemon's authoritative VT processor alone MUST answer automatic terminal queries while consuming live output.
GUI emulators MUST suppress those replies during rendering, checkpoint import, and replay.
Reader attachments MUST never generate terminal replies or acquire input authority from output.

The renderer MUST draw changed cells and preserve wide-cell and combining-sequence boundaries.
Visible terminal cells MUST retain 4.5:1 text contrast after attribute resolution without revealing concealed cells or altering terminal data.
The contrast check MUST include reversed, faint, selected and block-cursor cells.
Copy, search and screen readers MUST treat each concealed column as a space, including both columns of a wide character.
Selection MUST support character, word, line, and rectangular modes.
Rectangle highlighting and copy MUST include each intersected visible wide character in full.
Copy MUST remove terminal control sequences and preserve the selected visible text.
Search MUST include retained scrollback and identify its bounded scope.

The terminal MUST retain at most 10,000 scrollback lines and one MiB of decoded scrollback per session.
It MUST discard the oldest lines first and show the retained-history boundary.
Output transport gaps MUST be visible and recovered through the protocol's snapshot or replay contract.
The client MUST never continue a screen after silently dropping escape-sequence bytes.
Stop MUST preserve the reader until final byte and resize cursors are consumed, the user explicitly releases it, or retention expires.
An expired final-output lease or truncated drain MUST remain visible and MUST NOT be reported as complete output.

Operating-system clipboard requests from terminal output MUST require an explicit user action.
Terminal output MUST not launch programs, open URLs, or change clipboard contents by itself.
Unknown terminal sequences MUST be ignored by the bounded parser without affecting input ownership.

Status: `internal/dalgona/vtstate` holds the shared VT processor and the `VTStateV1` checkpoint adapter.
`internal/dalgona/gui/terminal` holds replica replay, selection, search, input encoding, and cell drawing.
Independent `VTStateV1` continuation fixtures cover every supported parser state with hand-derived resume oracles under `internal/dalgona/vtstate/testdata/fixtures/` and negative malformed-state cases under `testdata/invalid/`.
`internal/dalgona/gui/manage` holds the C49 Terminal component and its protocol client. Headless tests run them against a scripted daemon. Real PTY evidence remains open.
The real PTY evidence in T14 is not complete.

## D14. Prove document completeness

The document owner MUST supply the following evidence to [native verification](native-verification.md).
Each gate MUST identify the exact corpus, runtime versions, and platform used.

| Gate | Required evidence |
|---|---|
| Markdown | Server `marksani` patches for CommonMark and GFM cases render through typed blocks and layout in every client. |
| Selection | Cross-block copy exactly matches an independent expected text projection through streaming, reflow, and virtualization. |
| Unicode | Hangul, combining marks, emoji sequences, RTL runs, ligatures, and UTF-16 boundaries preserve text and selection. |
| Code | The registered language corpus highlights without altering or losing source bytes. |
| Diffs | Unified and split views preserve patch meaning, missing-blob states, and exact copied text. |
| Diagrams | Every server engine family and PNG asset renders correctly at all supported scales. |
| Math | Every required command group and environment renders, copies, exports, and exposes its semantic expression. |
| Images | Valid formats preview and send unchanged. Malformed headers and decompression cases fail within resource bounds. |
| Worker | Forced hangs, crashes, malformed frames, and resource breaches leave no child or goroutine leak. |
| Terminal | Independent VT fixtures and real shell sessions prove screen state, input, resizing, alternate screen, and replay recovery. |

Stress fixtures MUST include 10,000 messages, a 100,000-line code block, a 20,000-row table, and a 100,000-line diff.
Fixtures MUST include selection spanning unloaded pages and an active stream while earlier content is selected.
They MUST prove bounded resident caches and stable scroll anchors.
The [verification specification](native-verification.md) owns timing and whole-process memory targets.

Status: `internal/dalgona/gui/document` generates the four stress fixtures.
Its tests check the row window, the geometry cache budget, and the scroll anchor on each fixture.
`internal/dalgona/gui/transcript` draws the code, table, and diff fixtures and checks the rows that one frame places.
No test draws the 10,000 messages through the transcript.
Fixtures of these sizes for a selection across unloaded pages and for an active stream remain open.

## Primary sources

- [Gio project and architecture](https://gioui.org/).
- [The requested Gio Context7 reference](https://context7.com/git_git_sr_ht/~eliasnaur_gio).
- [Gio text widgets](https://pkg.go.dev/gioui.org/widget).
- [Gio list layout](https://pkg.go.dev/gioui.org/layout#List).
- [Chroma v3 source](https://github.com/alecthomas/chroma/tree/v3.1.0).
- [D2 compiler](https://github.com/d2lang/d2/tree/v0.11.0/d2lib).
- [Released marksani math package](https://pkg.go.dev/github.com/gosuda/marksani/math).
- [Nomnoml's source and SVG API](https://github.com/skanaar/nomnoml).
- [OpenType mathematical layout metrics](https://learn.microsoft.com/en-us/typography/opentype/spec/math).
- [STIX fonts and licenses](https://github.com/stipub/stixfonts).
- [The Charm ANSI parser](https://pkg.go.dev/github.com/charmbracelet/x/ansi).

Documentation examples MUST be checked against the selected upstream source revision.
An indexed example MUST not override the current API contract.
