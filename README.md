```text
         _\|/_
       ,'  |  `.
      /  ,---.  \__,.--------.._
     |  ( (@) )   _.-'          ``-.
     |   `---'  ,'                  `.
     |         /-._________          \
      \       ;           ``--.__     \
       `.     |                  `-.   |
         `-.__|                     `. |
                \                    | |
                 `.                 ,' |
                   `-._          _,'  ,'
                       ``--...--''  ,'
                                   '
```

# DoDo

A minimalist terminal TODO manager. Two priority lists, one keystroke per action, plain-text files you can read and edit anywhere.

```
 DoDo
 ╭─ ▲ HIGH · 2 ───────────────────────────────────╮
 │ ▌ 1  fix production bug                        │
 │   2  write report                              │
 ╰────────────────────────────────────────────────╯
 ╭─ ▽ LOW · 1 ────────────────────────────────────╮
 │   1  tidy desk                                 │
 ╰────────────────────────────────────────────────╯
```

## Features

- Two lists, **max** (high priority) and **min** (low priority), shown stacked on screen
- Mark tasks as done; they are logged with a timestamp in a separate view, newest first
- Plain text storage, one task per line
- Single static binary, standard library only, no external programs (Linux and macOS)
- Startup validation of all data files (see below)
- Hardened input handling: control characters are stripped, symlinks are refused (`O_NOFOLLOW` on opens), writes are atomic and fsynced, files are created with `0600`
- Single instance per data directory (file lock), so two copies cannot overwrite each other's edits
- Moves and completions are rolled back if the second write fails, so a task is never lost or duplicated
- Display-width aware layout: CJK and most emoji keep the box borders aligned
- `--archive N` trims a growing `done.txt` into numbered backup files

## Build

Requires Go and GNU Make (optional).

```sh
make              # build ./dodo
make test         # run the tests
make check        # vet + tests + golangci-lint + gofmt check
sudo make install # install to /usr/local/bin (PREFIX and DESTDIR are honoured)
```

Without make: `go build -trimpath -ldflags="-s -w" -o dodo .` (the flags make the binary about a third smaller; plain `go build -o dodo .` also works)

## Usage

```sh
./dodo            # use ~/.local/share/dodo (or $XDG_DATA_HOME/dodo), created if missing
./dodo /some/dir  # use the files in /some/dir
./dodo .          # use the files in the current directory
./dodo --archive 500 [dir]  # move the 500 oldest done entries to done.backup.<N>
```

`done.txt` only grows. Above 1 MiB, dodo shows a warning on the bottom line suggesting the `--archive` command; above 10 MiB it refuses to start (and the error mentions `--archive`). `--archive` still works on files up to 100 MiB.

`--archive N` moves the N oldest entries (by timestamp) to a new `done.backup.<number>` file, where the number is one more than the highest existing one (`done.backup.1`, `done.backup.2`, ...). It needs dodo to be closed, never modifies earlier backups, and refuses to touch a `done.txt` that fails validation. The backup is written before `done.txt` is rewritten, so a crash in between can only duplicate entries, never lose them. dodo never reads the backup files; they use the same line format and can be merged back by hand.

### Keys

| Key | Action |
|---|---|
| `↑` / `↓` or `j` / `k` | Move selection |
| `K` / `J` or `Shift+↑` / `Shift+↓` | Move the selected task up / down within its list |
| `Tab` or `←` / `→` | Switch between the max and min lists |
| `a` | Add a task to the active list |
| `e` | Edit the selected task in a pre-filled line editor |
| `d` | Delete the selected task |
| `x` | Mark the selected task as done |
| `m` | Move the selected task to the other priority |
| `v` | Open the done view |
| `?` | About (version, files, license) |
| `q` | Quit |

In the done view: `↑` / `↓` or `j` / `k` to scroll, `u` to send the selected task back to its max/min list (and remove it from `done.txt`), `v`, `Esc` or `q` to go back.

### Line editor (add / edit)

`←` `→` move, `Home` / `End` (or `Ctrl+A` / `Ctrl+E`) jump, `Backspace` / `Delete` erase, `Ctrl+U` clears up to the cursor, `Enter` saves, `Esc` cancels.

On narrow terminals the key hints at the bottom are trimmed (`…`), always keeping `q quit`.

## Files

All files live in `$XDG_DATA_HOME/dodo` (default `~/.local/share/dodo`), or in the directory passed as argument.

| File | Content |
|---|---|
| `high.txt` | High priority tasks, one per line |
| `low.txt` | Low priority tasks, one per line |
| `done.txt` | Completed tasks, created when you mark the first one |
| `done.backup.N` | Entries moved out of `done.txt` by `--archive` (1, 2, 3, ...) |
| `.lock` | Lock file that keeps a second instance out; safe to leave in place |

`done.txt` lines use this format:

```
2026-12-12 10:34 | max | clean the building
```

That is `date time | priority | task`, where priority is `max` or `min`. The done view sorts entries by date, newest first.

Pressing `x` appends to `done.txt` first and only then removes the task from its list; if saving the list fails, the done entry is removed again. `m` saves the destination list first and rolls it back if the source save fails. A failed write never loses a task.

## Startup validation

Before the screen opens, DoDo checks that every file:

- is a regular file (not a symlink) and is readable
- is smaller than 10 MiB (`done.txt` is warned about above 1 MiB, see `--archive`)
- has valid UTF-8, no control characters (including `\r` from CRLF files) and lines shorter than 4096 bytes

For `done.txt` it also checks that each line matches `YYYY-MM-DD HH:MM | max|min | task`, with a real date and a non-empty task.

If anything fails, DoDo lists each problem with file and line number, changes nothing and exits with code 1:

```
dodo: data files failed validation, nothing was modified:
  - done.txt:2: invalid date "2026-13-40 99:99"
  - done.txt:4: invalid priority "urgent" (want max or min)
```

Fix or remove the offending lines and run it again. A missing `done.txt` is fine.

## Notes

- Edits are saved immediately.
- Only one dodo can use a data directory at a time; a second one exits with an error. `flock` may be unreliable on network filesystems such as NFS.
- The lists are read once at startup: do not edit the files by hand while dodo is running, or the next save overwrites your edits.
- Files are written atomically (temp file + rename + directory fsync), so a crash cannot leave a truncated list. A crash in the middle of appending to `done.txt` can leave a partial last line; startup validation reports it and you fix it by hand.
- If a file exists but cannot be read, dodo stops with the error instead of showing an empty list.
- You can edit the `.txt` files by hand while DoDo is closed (see the lock note above). Keep `done.txt` in the format above or startup validation will refuse to run.

## Source

https://github.com/pedromgsanches/dodo

## License

GNU General Public License v3.0, see `LICENSE`.
