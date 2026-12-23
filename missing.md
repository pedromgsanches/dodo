# Missing items

Points that are still open, or were left as they are on purpose.

## Open

### Initial commit and CI
A git repository exists (`.gitignore` lists the `dodo` binary, `.dodo-*` temp files and `.lock`) but nothing has been committed yet. There is no CI; a minimal workflow running `make check` would be enough.

### Module path
`go.mod` declares `module github.com/pedromgsanches/dodo`. `go install` has not been tried and only works once the repository is pushed there.

### Not verified
- The built binary has not been exercised interactively in a real terminal.
- The directory fsync, the prompt's display-width handling and terminal restoration after a crash have no tests.

## Known limitations

- **Windows and BSD:** not supported. Terminal control uses termios ioctls (Linux and macOS only); under WSL the Linux binary works.
- **Wide characters:** widths come from a small hand-written table (CJK, Hangul, fullwidth forms, common emoji). Some emoji and ZWJ sequences may still misalign the box borders on some terminals.
- **Partial last line:** a crash while appending to `done.txt` can leave a partial line; startup refuses to run until it is fixed by hand.
- **Rollback failures:** if the rollback after a failed `x` or `m` also fails, a task can end up in both places. The error message says so.
- **Stale reads:** the lists are loaded once; edits made by other programs while dodo runs are overwritten on the next save.
- **Archive crash window:** a crash between writing `done.backup.N` and rewriting `done.txt` duplicates entries (nothing is lost). Running `--archive` again would archive some of them twice.
- **No restore command:** `done.backup.N` files are never read back by dodo; merge them into `done.txt` by hand if needed.
- **Locking:** `flock` may be unreliable on network filesystems such as NFS.
- **Shared data directory:** a directory passed as an argument keeps its existing permissions; the app does not check ownership or mode.
- **Duplicate done entries:** identical entries (same minute, priority and text) are indistinguishable, so `u` removes the first match. Harmless, left as is on purpose.
