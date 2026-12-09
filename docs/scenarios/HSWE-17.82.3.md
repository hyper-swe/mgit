# HSWE-17.82.3: a one-line edit prints a context hunk

## What happens

1. A task edits one line of a 30-line file and commits.
2. `mgit diff --from <first> --to <second>` and `mgit show <second>` print one hunk, `@@ -12,7 +12,7 @@`, holding the changed line and three unchanged lines on each side.
3. `--unified N` (or `-U N`) on either command sets the number of unchanged lines; `--unified 0` prints only the changed lines. A negative value is refused.
4. The `mgit_diff` MCP tool prints the same hunks. Its `context` input sets the number of unchanged lines (default 3); a value larger than the file prints the whole file, as the tool did before. A negative, fractional or non-number value is refused.

Before this change, the commands and the MCP tool printed every line of the file under a header built from line counts, and `--unified` had no effect.

## The rule

Hunks follow git's form: real line numbers in each header, changes no more than twice the context apart share a hunk, and an added or deleted file shows its empty side as `0,0`. A stored hunk with no added or removed lines (for example from a mode-only change, if the store records one) prints its file header and no hunk; before, its unchanged lines were printed. The rendering changes the text output only. The `--json` output, the `--stat` counts and the patch that `mgit squash --to-git` exports are unchanged.

## Tests

- `TestFormatUnified_OneLineEdit_ThreeLinesOfContext` and `TestFormatUnified_AddedAndDeletedFile_GitHeaders` in `internal/service/diff_context_test.go`.
- `TestDiffCLI_OneLineEdit_PrintsContextHunk` in `cmd/mgit/diff_context_test.go` builds the binary and runs both commands.
- `TestMCP_DiffTool_ContextInput` in `internal/mcp/newtools_test.go` covers the MCP tool and its `context` input.
