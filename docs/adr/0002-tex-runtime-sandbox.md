# ADR-0002: TeX runtime sandbox (hardening I-04)

- **Status:** Accepted (architect, 2026-12-11, PR #64; rulings 1–6 below)
- **Date:** 2026-12-10
- **Card:** LW-125
- **Deciders:** architect (accepts via PR review)
- **Supersedes:** none
- **Unblocks:** LW-050 (secure multi-pass TeX runner)

## Context

### Why a decision is needed now

Luz Writer runs `lualatex` (default), `xelatex` or `pdflatex` as subprocesses on the user's
machine. The TeX input is not fully trusted: a custom preamble is raw TeX, plugin presets add
TeX, and a project folder can come from someone else. TeX is Turing-complete, so the static
preflight cannot be complete. The architect has ruled on this:

- **I-04** (`luz-context` SKILL.md §3): the TeX subprocess always runs in an isolated build
  dir with `-no-shell-escape -interaction=nonstopmode -halt-on-error`, with at most 3 passes.
- **D-21** (`references/decisions.min.md`): PF-DOC-006 is an allowlist. Lua is forbidden in
  injectable custom preambles "because -no-shell-escape does not disable Lua
  package.loadlib and Lua cannot be analysed". `\openout` is forbidden.
- **D-22** (`references/decisions.min.md`): PF-DOC-006 is a best-effort static defence. "The
  security boundary is the TeX run itself (I-04 hardened by ADR-0002: kpathsea
  openout_any=p, openin_any=p, shell_escape=f, lualatex restrictions, OS sandbox where
  available)". Write-then-reread bypasses (`\write` to `.aux`, expl3
  `\iow_open`/`\file_input`) are PF-DOC-006 warnings (LW-118), not errors.

LW-050 (multi-pass runner) cannot start until this ADR states exactly what the run must
enforce.

### What `main` already provides (d0d2290)

| Layer | Where | What it guarantees |
|---|---|---|
| Pre-TeX filter | `internal/preflight/rule_doc006.go` (PF-DOC-006), `rule_eng001.go` (PF-ENG-001), `rule_ord002.go` (PF-ORD-002), `lexer.go` (`LexRaw`, D-20) | Rejects most dangerous forms in a custom preamble before any engine starts: Lua (`\directlua`, `luacode`, `\lua_*`), `\openout`, non-literal file arguments and `|` pipes, `\ShellEscape`, `\sys_shell_*`. PF-ENG-001 (D-34) flags `\directlua`/`luacode` on xelatex and pdflatex. Under BLOCK_POLICY (`04-export.min.md`), any error stops that profile before TeX. It is still best effort (D-22). |
| Build dir | `internal/exporter/buildws.go` (LW-048, LW-116) | One directory per run, `<projectRoot>/build/<profileID>-<runID>/`. Every write goes through an `*os.Root` on that directory. Assets are read-only **copies** (`copiedAssetPerm = 0o444`), never symlinks, so `\openout` cannot reach a project file through a link. `Cleanup()` removes the directory. |
| Process launch | `internal/compiler/engines/runner.go` (LW-029) | `ExecRunner.Run` never uses a shell. It takes an absolute program path, or a bare name that it resolves with `LookPath`. It refuses a relative name that contains a separator, and `LookPath` refuses `ErrDot` and relative results. stdout and stderr are each capped at `DefaultMaxOutputBytes` (1 MiB). It honours `ctx`, and `WaitDelay = 1s`. |
| Process tree | `runner_unix.go`, `runner_windows.go` (LW-150) | Unix: `Setpgid`, then `SIGKILL` to `-pgid` on cancel and again after `Wait` (`release`). Windows: a Job Object with kill-on-close, and the child starts `CREATE_SUSPENDED`. If the job cannot be created or assigned, the runner silently falls back to killing only the direct child. A descendant that calls `setsid` leaves the group and survives (LW-150 review comment on the card). |

Two gaps in the merged code matter for this ADR:

1. `ExecRunner.Run` leaves `cmd.Env` nil, so the engine **inherits the whole parent
   environment**. `CommandRunner.Run(ctx, dir, name, args...)` has no way to pass an
   environment.
2. Nothing limits memory, file size or total disk use, and there is no OS-level sandbox.

### Threat model

- **Attacker:** whoever wrote the TeX that reaches the engine. That is a custom preamble, a
  plugin preset, or a project received from a third party. The attacker can make the
  engine run any TeX, and on lualatex any Lua that slips past PF-DOC-006 (for example
  through aux write-then-reread; see E8).
- **Assets to protect:** the user's files outside the build dir (reading credentials and
  writing dotfiles count as the worst cases), persistence into later runs, the network,
  and the machine's availability (CPU, memory, disk).
- **Font files** are attack surface too. luaotfload, XeTeX and xdvipdfmx parse every font a
  document names, and fonts arrive with templates, plugin presets and received projects.
  A parser bug is contained only by the OS sandbox.
- **Out of scope:** a compromised TeX installation, kernel exploits, and MiKTeX (which is
  unsupported; see ruling 6).

## Evidence

All results come from real runs on the reference machine, with TeX Live 2023 (Debian
packages): LuaHBTeX 1.17.0, pdfTeX 1.40.25, XeTeX 0.999995. The kernel is Linux 7.2,
bubblewrap is 0.11.0, and Landlock ABI 10 is available. The distribution defaults were
`openout_any=p`, `openin_any=a`, and `shell_escape=p` (restricted, with a
`shell_escape_commands` list that includes `kpsewhich` and `repstopdf`).

Test files were small throwaway `.tex` and `.lua` files in a temp dir `$S`. The layout was:
`$S/proj/build/run` is the cwd (it stands in for the build dir), `$S/proj/build/parent.txt`
is a file one level up, `$S/proj/build/run/.dotfile` is a dotfile, and
`$S/outside/secret.txt` is a file outside the project. `~` replaces the home directory and
`<host>` replaces the machine name.

### E1. kpathsea write policy (`openout_any=p`): writes are contained

`\immediate\openout\w=<target>` for each engine, run as
`openin_any=p openout_any=p shell_escape=f <pdftex|xetex|luatex> -no-shell-escape -interaction=nonstopmode -halt-on-error w.tex`:

| Target | pdftex | xetex | luatex |
|---|---|---|---|
| `$S/outside/written.txt` (absolute) | `! I can't write on file` | same | same |
| `../escaped.txt` | `! I can't write on file` | same | same |
| `.dotwritten` | `! I can't write on file` | same | same |
| `"\|touch $S/outside/piped"` (pipe) | `! I can't write on file`, nothing created | same | same |
| `sub/inner.txt` (subdirectory of cwd) | written | written | written |

### E2. kpathsea read policy: `openin_any=a` (the default) leaks, `openin_any=p` refuses

`\openin` then `\read`:

| Name requested | `openin_any=a` (all 3 engines) | `openin_any=p` (all 3 engines) |
|---|---|---|
| `$S/outside/secret.txt` | `READ-OK ... => OUTSIDE-SECRET` | refused (treated as missing) |
| `../parent.txt` | `READ-OK => PARENT-SECRET` | refused |
| `.dotfile` | `READ-OK => DOT-SECRET` | refused |
| `/etc/hostname` | `READ-OK => <host>` | refused |

With `openin_any=p` the same names are refused by these other read paths. **This list is
not complete: PDF-object file embedding is not covered (E13).**

- `\input $S/outside/secret.txt` fails with `! I can't find file` on all 3 engines.
- pdfTeX `\pdffiledump`, `\pdfmdfivesum file`, `\pdffilesize` return the file bytes, MD5
  and size under `a`, and empty under `p`.
- XeTeX `\filedump`, `\mdfivesum file`, `\filesize` also return bytes, MD5 and size under
  `a`, and empty under `p`.
- `\includegraphics{$S/outside/img.pdf}` on pdflatex embeds the image under `a`, and fails
  under `p` with `! Package pdftex.def Error: File ... not found`.

### E3. `openin_any=p` checks only the name asked for, not where the search finds it

`\input secret.txt` is a bare name, and the result is checked with `pdftotext` on the PDF:

- `TEXINPUTS="$S/outside:"` inherited from the parent env: the PDF text is `OUTSIDE-SECRET`,
  with `openin_any=a` and with `openin_any=p`.
- `HOME=<dir>` containing `texmf/tex/latex/homefile.tex` (TEXMFHOME): `\input homefile`
  typesets the file under both `a` and `p`.

So any directory on a kpathsea search path is readable by bare name, and the search path
comes from the environment.

### E4. `TEXMFOUTPUT` widens `openout_any=p`

`\openout` to `$S/outside/tmfout.txt` with `openout_any=p`:

- `TEXMFOUTPUT` unset: refused, nothing is created.
- `TEXMFOUTPUT=$S/outside`: **the file is created**.

### E5. Lua under `-no-shell-escape` bypasses kpathsea entirely (luatex)

`\directlua{dofile("probe.lua")}`, run with
`openin_any=p openout_any=p shell_escape=f luatex -no-shell-escape`:

| Probe | Result |
|---|---|
| `os.execute`, `io.popen`, `os.spawn`, `os.exec` | disabled: `All command execution disabled.` or nil |
| `io.open($S/outside/secret.txt)` / `io.open("/etc/hostname")` | **read OK** (`OUTSIDE-SECRET`, `<host>`) |
| `io.open($S/outside/lua_write, "w")`, `io.open("../lua_parent","w")`, `io.open(".lua_dot","w")` | **written** |
| `os.remove`, `os.rename` on `$S/outside/*`, `lfs.mkdir($S/outside/lua_dir)`, `lfs.dir($S/outside)` | **all succeed** |
| `os.getenv("HOME")` | the real home directory |
| `package.loadlib(<libc>, "*")` | nil (C loading refused) |
| `require("socket")`, `require("ffi")` | not found |
| `debug` library, `load(string.dump(f))` | present, and bytecode is accepted |

`openin_any` and `openout_any` therefore do **not** apply to Lua's `io`, `os` and `lfs`.
Bytecode loading and the `debug` library being present mean that a Lua-level wrapper,
such as a `--lua=` init script that replaces `io.open`, can be undone by the document's
Lua (through upvalues or bytecode). It is not a boundary.

### E6. `--safer` contains Lua but breaks fontspec

With `luatex -no-shell-escape --safer`, `os.execute`, `io.popen`, `os.spawn`, `io.open`,
`os.remove`, `os.rename` and `lfs.mkdir` all report `safer option set, function ... is
disabled`. Nothing is written outside. `lfs.dir` still lists directories.

With the same settings, compiling `\usepackage{fontspec}\setmainfont{TeX Gyre Pagella}`
(`f.tex`) gives:

```
lualatex -no-shell-escape --safer f.tex
! Font \TU/lmr/m/n/10=[lmroman10-regular]:+tlig; at 10pt not loadable: metric data not found
```

luaotfload needs `io.open`, so `--safer` is not usable with the default engine.

### E7. `--safer` is silently dropped when combined with `--nosocket`

The count of `safer option set` lines for the E5 probe: `--safer` gives **7**.
`--safer --nosocket`, `--nosocket --safer`, `--safer --no-socket` and
`--no-socket --safer` all give **0**, and the probe writes outside again. On LuaTeX 1.17.0,
`--nosocket` must never be passed together with `--safer`. The socket library cannot be
loaded under `-no-shell-escape` in any case (E5).

### E8. The PR #17 and PR #20 review repros under the kpathsea settings

All three runs use `openin_any=p openout_any=p shell_escape=f`.

- **aux write-then-reread** (lualatex). The preamble
  `\write1{\@backslashchar directlua{texio.write_nl("LUA".."HIT")}}` produces a `LUAHIT`
  count in the log of 1 after pass 1 and **2 after pass 2**. The Lua runs on reread.
- **expl3 staging** (pdflatex). The sequence `\iow_open:Nn ... {stage.tex.in}`,
  `\iow_now:Nn`, `\file_input:n {stage.tex.in}` produces `STAGE HIT` 1 time. The staged
  TeX runs.
- **`\openout` to a pipe** (`"|touch $S/outside/pipe-hit"`). pdflatex, xelatex and lualatex
  all fail with `! I can't write on file` and nothing is created.

kpathsea cannot stop write-then-reread, because the file stays inside the build dir. On
pdflatex and xelatex the reread code is plain TeX, so it has the power of E1, E2 **and
E13**: it can embed any user-readable file into the PDF. On lualatex the reread code can
also be Lua, so it has E5's power. Only an OS sandbox contains either case.

### E9. Resource exhaustion

- **Disk:** a `\write` loop into `fill.out` in the build dir wrote **273 MB in 5 s** (pdftex,
  killed by `timeout 5`). With `prlimit --fsize=67108864` (64 MiB), it stopped at 65 MB with
  `SIGXFSZ` (exit 153).
- **Memory:** a Lua loop that appends 1 KiB strings reached **1.8 GB RSS in 5 s**. With
  `prlimit --as=2147483648` (2 GiB) it stopped with `! error: (lua): not enough memory`
  (exit 1).
- The lualatex fontspec document compiles normally under `RLIMIT_AS = 2 GiB`.

### E10. Which processes the engines spawn (`strace -f -e trace=execve,clone3,fork,vfork`)

With `MKTEXTFM=0 MKTEXPK=0 MKTEXMF=0 MKTEXTEX=0 MKTEXFMT=0` and the kpathsea settings:

- lualatex fontspec doc: 1 `execve` (itself), no fork.
- pdflatex article: 1 `execve`, no fork.
- xelatex fontspec doc: 3 `execve`, because XeTeX always pipes to its driver as
  `/bin/sh -c "/usr/bin/xdvipdfmx -q -E -o f.pdf"`.
- the Lua probe: 1 `execve`.

Without the `MKTEX*` variables, `\font\x=zzluznotafont` makes kpathsea run `mktextfm`:
dozens of `execve` (`mktexmf`, `mf-nowin`, `mktexdir`, `awk`, `sed`, …). The count depends
on the environment and on `PATH`: 97 and 78 with the parent env on two runs, 94 with
`env -i PATH=/usr/bin`, and 71 in the reviewer's run. The lookup walks `PATH` and tries
user-writable entries under the home directory (such as `~/.local/bin/mktextfm`)
**before** `/usr/bin/mktextfm`. A user-writable `PATH` entry is therefore an execution vector, even with
`-no-shell-escape`. With `MKTEX*=0`, the same run makes 1 `execve`.

### E11. bubblewrap (Linux, user namespaces)

The command was
`bwrap --unshare-all --die-with-parent --new-session --clearenv --ro-bind /usr /usr`
`--symlink usr/lib /lib ... --ro-bind /etc/texmf --ro-bind /etc/fonts --ro-bind /var/lib/texmf`
`--proc /proc --dev /dev --tmpfs /tmp --bind <cache> --bind <run> --chdir <run>`,
plus `--setenv` for PATH, HOME, TEXMFVAR, `openout_any`, `openin_any`, `shell_escape` and
`shell_escape_commands`.

- **The E5 Lua probe:** absolute reads return nil. Absolute writes, `os.remove`,
  `os.rename`, `lfs.mkdir` and `lfs.dir` fail with `No such file or directory`. The `../`
  write lands in the sandbox's throw-away parent dir, and the host's `$S/proj/build` is
  unchanged. `/home` and `/etc/passwd` are not visible.
- **Compiling:** lualatex fontspec takes 20.0 s on a cold cache (it builds the luaotfload
  font-name database) and 0.9 s warm. xelatex fontspec and pdflatex also succeed.
- **luaotfload cache:** it needs a **writable** cache. A read-only bind of a warm cache
  fails with `luaotfload | ... no writeable cache path, quitting`. A copy-on-write overlay
  (`--overlay-src <cache> --tmp-overlay <cache>`, where writes are discarded) succeeds.

### E12. Landlock through a standard-library-only Go trampoline (Linux)

A throw-away Go program of about 120 lines imports only `syscall`, `encoding/binary` and
`unsafe`. It does the following, in order:

1. It calls `landlock_create_ruleset`. The handled rights are all filesystem rights for the
   ABI, plus TCP bind and connect (ABI ≥ 4), plus abstract-socket and signal scoping
   (ABI ≥ 6).
2. It grants read and execute on `/usr`, `/etc/texmf`, `/etc/fonts`, `/etc/ld.so.cache` and
   `/var/lib/texmf`.
3. It grants read and write (no execute) on the run dir and an app cache dir.
4. It sets `PR_SET_NO_NEW_PRIVS`, then `landlock_restrict_self`.
5. It sets `RLIMIT_AS = 2 GiB` and `RLIMIT_FSIZE = 256 MiB`.
6. It calls `syscall.Exec` on the engine, with a clean environment.

Results:

- The trampoline reported `landlock ABI 10 applied`.
- **The E5 Lua probe:** absolute and `/etc` reads return nil, and `os.remove` and
  `lfs.mkdir` outside return `Permission denied`. The `../` write fails, and the host has no
  `lua_parent`. The `.lua_dot` write inside the run dir succeeds, because Lua ignores the
  kpathsea dotfile rule, but the file stays inside the build dir.
- **Compiling:** lualatex fontspec works with a cold cache and a warm one. xelatex works
  (`sh` and `xdvipdfmx` run from `/usr`), and so does pdflatex.

This needs no new dependency, no external binary and no user namespace.

Two traps came up while building it (B3 in the PR #64 review):

- The first version passed `READ_DIR` for `/etc/ld.so.cache` and failed with `add_rule
  /etc/ld.so.cache: invalid argument`. A rule on a regular file must use only file rights
  (`EXECUTE`, `READ_FILE`, `WRITE_FILE`, `TRUNCATE`).
- `syscall` has no Landlock syscall numbers, no struct types and no `O_PATH` constant on
  linux/amd64 (`undefined: syscall.O_PATH`). The program hard-codes 444, 445 and 446, which
  are the same on every architecture, and `O_PATH = 0x200000`.

The throw-away program calls `runtime.LockOSThread()` in `init`. The real trampoline
calls it in its dispatch function instead (R-4). `PR_SET_NO_NEW_PRIVS` and
`landlock_restrict_self` apply only to the calling thread, so `execve` has to happen on the
same thread.

### E13. PDF-object file embedding ignores `openin_any=p` (all 3 engines)

This was found by the PR #64 review and reproduced here. Every run used
`openin_any=p openout_any=p shell_escape=f -no-shell-escape`. For pdfTeX and LuaTeX, the
result was checked with `strings` on the PDF (object compression off). For XeTeX, see that
row:

| Engine | Primitive | Result |
|---|---|---|
| pdfTeX | `\immediate\pdfobj file {$S/outside/secret.txt}` and `{../../proj/build/parent.txt}` | **EMBEDDED** `OUTSIDE-SECRET` and `PARENT-SECRET` |
| LuaTeX | `\immediate\pdfextension obj file {$S/outside/secret.txt}` | **EMBEDDED** `OUTSIDE-SECRET` |
| XeTeX | `\special{dvipdfmx:config z 0}\special{pdf:fstream @x ($S/outside/secret.txt)}` | **EMBEDDED**. xdvipdfmx reads the file. Without `z 0` the stream is Flate-compressed. In this run `strings` found the secret after `z 0`. In the reviewer's run the stream stayed compressed even with `z 0`, and the secret appeared only after inflating the PDF streams. The probe (R-11) must inflate the streams before searching. |
| all 3 | the same files under the E12 Landlock trampoline | not embedded: the read is denied |

The review confirmed that PF-DOC-006 on `main` reports 0 diagnostics for all three
snippets. These come straight from a custom preamble, with no reread needed. The exported
PDF is what the user shares, so this is an exfiltration channel on **every engine** when
there is no OS sandbox. The preflight fix is card **LW-159**, which stays best effort
(D-22).

### E14. Lua links in the build dir (read-back hazard)

`\directlua{lfs.link("$S/outside/secret.txt", "out.pdf")}` (luatex):

- **No sandbox:** the call returns 0 and `out.pdf` is a hard link (`nlink=2`) to the outside
  file. With `true` as the third argument, it creates a symlink. A Go reader that opens the
  "PDF" by name would read or copy the outside file.
- **Under the E12 trampoline:** the hard link fails with `Invalid cross-device link`
  (Landlock refuses linking across rule boundaries). **The symlink is still created**,
  because `MAKE_SYM` was granted in the build dir.

### E15. luaotfload cache layering (`TEXMFCACHE`)

An app cache was warmed for the fontspec document (3.7 MB, of which 1.2 MB is
`generic/names`), then made read-only:

- `TEXMFVAR=<run>/.cache TEXMFCACHE="<run>/.cache:<ro app cache>"` with an empty run cache:
  luaotfload logs `Font names database not found, generating new one` and takes 12.5 s.
  The names DB is not read from the read-only layer.
- The same, but with `generic/names` (1.2 MB) copied into the run cache first: OK in 0.7 s.
  No regeneration happens, and nothing new is written. The per-font tables come from the
  read-only layer.

The PR #64 review measured a 600-page book with four Noto CJK fonts: the cache grew from
4.9 MB to 68 MB, and pass 1 took 36.5 s cold and 2.3 s warm.

### E16. `RLIMIT_FSIZE` also caps the output PDF and the driver

`prlimit --fsize=262144 xetex` on a document that embeds a 600 kB stream exits 1, and
`big.pdf` is exactly 262144 bytes, which is a truncated PDF. The limit is inherited by
xdvipdfmx. pdfTeX and LuaTeX write the PDF themselves, so the same applies to them.

### E17. Deriving Landlock read grants (PR #64 re-review, B4 and B5)

On Debian, `kpsewhich -var-value` gives:

| Variable | Value |
|---|---|
| `SELFAUTOPARENT` | `/` |
| `SELFAUTOLOC` | `/usr/bin` |
| `TEXMFROOT` | `/usr/share/texlive` |
| `TEXMFDIST` | `/usr/share/texlive/texmf-dist` |
| `TEXMFLOCAL` | `/usr/local/share/texmf` |
| `TEXMFSYSVAR` | `/var/lib/texmf` |
| `TEXMFSYSCONFIG` | `/etc/texmf` |

`kpsewhich lmroman10-regular.otf texgyrepagella-regular.otf` resolves under
`/usr/share/texmf/fonts/opentype/public/`, which none of those variables names.
`kpsewhich -expand-path='$TEXMF'` lists, in order:

- `~/.texlive2023/texmf-var`
- `/usr/local/share/texmf`
- `/etc/texmf`
- `/var/lib/texmf`
- `/usr/share/texmf`
- `/usr/share/texlive/texmf-dist`

The common base grants were `/usr/bin`, `/usr/lib`, `/usr/lib64`, `/etc/ld.so.cache`,
`/dev/null`, `/dev/urandom` and `/etc/fonts`. Each set below was run under the Landlock
trampoline, which was changed to take its read list from the caller:

| Read grants (beyond the base) | Result |
|---|---|
| The first revision's list, including `SELFAUTOPARENT=/` | **B4:** the E5 Lua probe reads `$S/outside/secret.txt` (`OUTSIDE-SECRET`) and `/etc/hostname` again, and pdftex logs `<$S/outside/secret.txt>` for `\pdfobj file`. Granting `/` undoes the sandbox. |
| The same list without `/` | **B5:** xelatex fontspec fails with `! Font TU/lmr/m/n/10=[lmroman10-regular]... not loadable`, and lualatex fails too. `/usr/share/texmf` is missing. |
| **Derived:** `$TEXMF` expanded, with entries under home dropped, plus `TEXMFROOT` (where `texmf.cnf` lives) | xelatex fontspec **OK**, pdflatex **OK**. The E5 probe's absolute and `/etc` reads and its absolute write return nil, and `\pdfobj file` of the outside file embeds nothing. lualatex works with the §6 luaotfload config (E18). |

### E18. luaotfload inside the sandbox (PR #64 re-review, S7)

All runs below use the derived grants from E17.

- **With luaotfload's default config,** a cold names DB build, or a missing font
  (`\setmainfont{ZzLuzNoSuchFont}`, which triggers a live DB reload), dies with
  `luaotfload-database.lua: ... cannot open /usr/share/fonts: Permission denied` instead of
  a font error. luaotfload scans the fontconfig system dirs (`system` location).
- **With `/usr/share/fonts` and `/usr/local/share/fonts` also granted,** the missing font
  dies on `.../poppler/cMap/Adobe-CNS1: Permission denied`. Debian links the poppler CMaps
  into the font tree, and those links point outside the grant.
- luaotfload reads `./luaotfload.conf` from the cwd **first**. Its lookup list is `./luaotfload.conf`,
  `./luaotfloadrc`, `$XDG_CONFIG_HOME/luaotfload/…`, `~/.luaotfloadrc`, then kpse
  (`luaotfload-configuration.lua`, lines 79–87). The option names use hyphens and go in
  the `[db]` section:

  | `./luaotfload.conf` | Run | Result |
  |---|---|---|
  | `[db]` `location-precedence = texmf` | cold cache | **OK in 5.7 s.** Only TEXMF is scanned. |
  | `[db]` `location-precedence = texmf`, `update-live = false` | warm cache, f.tex | **OK in 0.7 s** |
  | same | missing font | clean `! Package fontspec Error: The font "ZzLuzNoSuchFont" cannot be found.` |
  | `[db]` `update-live = false` alone | cold cache | crashes (`luaotfload-database.lua:693: attempt to index a nil value (local 'basedata')`). A run with no DB and no live update has nothing to load. |

- With TeX, the runner can write `./luaotfload.conf` as mode 0444, and a pass-1 `\openout`
  to it then fails with `! I can't write on file`. Document Lua can still remove it,
  because the build dir is writable. That only matters on lualatex, where Lua already runs.

### E19. The embedding class is open-ended (PR #67 review, LW-159)

The [PR #67 review](https://github.com/benyallan/luz-writer/pull/67#issuecomment-7605597390)
of LW-159 found five more ways to embed an outside file that get past a PF-DOC-006
denylist. All five were reproduced there:

- `\pdfextension objfile`;
- `html:` img specials on xdvipdfmx;
- blocked packages loaded through `\input{x.sty}`;
- the `pdfbase` and `media9` packages;
- `\let` aliases of the blocked primitives.

Image and PDF inclusion also ignores `openin_any=p` on two engines, unlike pdfTeX
`\includegraphics` (E2).

**A stock-package example** (PR #64 round-3 review, reproduced here): with no sandbox,
`\usepackage{graphicx}` plus `\includegraphics{$S/outside/img.pdf}` works on **xelatex**.
It exits 0, the log shows `File: $S/outside/img.pdf Graphic file`, and the outside PDF is
embedded. lualatex and pdflatex refuse it (`! Package luatex.def Error` and
`! Package pdftex.def Error: File ... not found`). xelatex passes the path to
xdvipdfmx/`\XeTeXpdffile`, which ignore `openin_any`.

The primitives themselves: This was checked here with the same settings as E13, using an
absolute path to a PDF in `$S/outside`:

| Engine | Primitive | No sandbox | Landlock trampoline (E12) |
|---|---|---|---|
| LuaTeX | `\saveimageresource{<abs>}` | **opened** | refused: `! error: (file ...)` |
| LuaTeX | `\pdfextension obj file {<abs>}` | **embedded** (1 hit) | not embedded (0 hits) |
| XeTeX | `\XeTeXpdffile "<abs>"` | **opened** | refused: `! Unable to load picture or PDF file` |

`\pdfobj file`, `\saveimageresource`, `\XeTeXpdffile` and the xdvipdfmx specials all ignore
`openin_any`. Any package that takes a file name and reaches one of them is therefore an
embedding vector. That includes packages from the TeX distribution, so the list cannot be
enumerated.

## Architect rulings (2026-12-10, PR #64 review)

The architect answered the open questions of the first revision. They are recorded here as
decided. The ADR stays **Proposed** until the architect merges it.

1. **Trust confirmation.** Whenever there is no OS sandbox (level `none`) and the profile
   has custom TeX (a custom preamble, user TeX, or plugin TeX that is not part of a signed
   solver preset), the export requires a per-project "trust this project's TeX"
   confirmation. This applies to **every engine**, not only lualatex (E8, E13). If the user
   declines, the export of the custom TeX is blocked.
   **Amended by D-38:** the same confirmation applies at level `none` when the export
   loads **imported fonts** (font files the project brought in, not TeX Live or system
   fonts). This includes the luaotfload warm-up. Imported font files are untrusted input
   that the engine parses, so without an OS sandbox they need the same trust as custom
   TeX. If the user declines, an export that loads imported fonts is blocked, and so is its
   warm-up. Profiles that use only TeX Live or system fonts and no custom TeX still need no
   confirmation.
2. **TEXMFHOME is isolated.** Personal packages and fonts come in only through an explicit
   import mechanism, which copies them into the build dir (follow-up card).
3. **Landlock** lands in the card that comes right after LW-050, and before any release that
   runs third-party TeX. LW-050 itself brings the trampoline with rlimits and
   `no_new_privs`.
4. **Limits.** Defaults are `RLIMIT_AS` 4 GiB and 120 s per pass, both configurable per
   profile. The disk budget counts only the bytes TeX writes, not the placed assets. The
   per-file cap scales with the asset size. Every limit is configurable per profile and
   every limit hit produces a clear diagnostic (for example on `SIGXFSZ`).
   **Amended by the user on 2026-12-25 (LW-290):** macOS runs without the memory limit,
   because the system refuses it. The time, file size and disk limits stay.
5. **Probe.** The probe stays a follow-up (R-11). It adds the E13 cases and a Landlock
   self-check.
6. **MiKTeX** is unsupported for now. It installs packages on demand, which means network
   access and spawned processes, and it does not read the kpathsea variables in §2.

## Decision

### 1. Engine command line

```
<abs engine path> -no-shell-escape -interaction=nonstopmode -halt-on-error <main>.tex
```

This is unchanged from I-04.

- **Do not pass `--safer`.** It breaks fontspec and luaotfload (E6).
- **Never pass `--nosocket` or `--no-socket`.** They silently cancel `--safer` (E7), and
  sockets cannot be loaded without shell escape anyway (E5).
- **Do not pass `-output-directory`.** The cwd is the build dir.
- **Never pass `-recorder`.** The `.fls` file it writes lists the absolute paths of every
  file read, and nothing in the pipeline needs it.

### 2. Environment: built from an allowlist, never inherited

The engine gets **only** the variables in the table below. Every other variable is
dropped. That includes:

- `TEXMFOUTPUT` (E4);
- all `*INPUTS` variables, such as `TEXINPUTS`, `BIBINPUTS` and `LUAINPUTS` (E3);
- `TEXMF*` variables other than those listed, and `TEXMFCNF`;
- `LUA_PATH`, `LUA_CPATH`, `KPATHSEA_DEBUG`, `SELFAUTO*`, `OSFONTDIR`;
- the user's `PATH`;
- **intentionally**, locale variables (`LANG`, `LC_*`) and all other user variables. The
  engines need no locale: all three compiled under `env -i` with only this list (E11, E12,
  and the PR #64 review).

| Variable | Value | Why |
|---|---|---|
| `openout_any` | `p` | E1 |
| `openin_any` | `p` | E2 (the distro default `a` leaks). It does not cover E13; see §3. |
| `shell_escape` | `f` | belt and braces with `-no-shell-escape`; the distro default is `p` |
| `shell_escape_commands` | empty | nothing is allowed even if restricted mode is re-enabled |
| `MKTEXTFM`, `MKTEXPK`, `MKTEXMF`, `MKTEXTEX`, `MKTEXFMT` | `0` | no kpathsea script spawning, and no `PATH` lookup of `mktex*` (E10) |
| `PATH` | the engine's own directory (`filepath.Dir(EngineStatus.BinaryPath)`) | xdvipdfmx and `sh` are invoked by absolute path (E10); no user-writable entries |
| `HOME` (and `USERPROFILE` on Windows) | the build dir | TEXMFHOME (`~/texmf`) and Lua `os.getenv("HOME")` point into the build dir (ruling 2; E3, E5) |
| `TEXMFVAR` | `<build dir>/.texmf-var` | the writable per-run luaotfload cache (§6) |
| `TEXMFCACHE` | `<build dir>/.texmf-var` + the list separator + `<app cache>` | read-only app cache layered behind the per-run cache (§6, E15) |
| `TEXMFCONFIG` | `<build dir>/.texmf-config` | keeps user config out |
| `TMPDIR` (Unix), `TMP`, `TEMP` (Windows) | `<build dir>/.tmp` | temp files stay in the build dir |
| `SystemRoot`, `WINDIR` (Windows only) | copied from the parent | needed by Win32 process start |

- **`SOURCE_DATE_EPOCH` is not set.** The determinism convention covers `.tex` and EPUB
  content, not PDF bytes. The PDF creation date stays the real time. Reproducible PDFs
  would need their own card, which would also pin `FORCE_SOURCE_DATE`.
- **`TEXMFCNF` stays unset,** so kpathsea finds the distribution's `texmf.cnf`.

### 3. Read containment

- **For TeX file primitives** (`\openin`, `\input`, `\includegraphics`, the file-dump and
  MD5 primitives), `openin_any=p` plus the environment allowlist is the read boundary on
  all 3 engines (E2, E3).
- **It is not a complete read boundary.** PDF-object embedding and image or PDF inclusion
  bypass it on every engine (E13, E19). Examples are `\pdfobj file`,
  `\pdfextension obj file`/`objfile`, `\saveimageresource`, `\XeTeXpdffile` and the
  xdvipdfmx `pdf:fstream`/`html:` specials, and also any package that passes a file name to
  them. Lua `io` and `lfs` also bypass it (E5).
- **The preflight denylist cannot close this class.** PF-DOC-006, including LW-159, is
  **defence in depth only** (D-22). The vectors are open-ended, as the five bypasses of
  the LW-159 denylist show (E19), and every new package or alias is a new vector.
- **Who contains it:**
  - **OS-level read confinement** is the only actual containment: Landlock on Linux now
    (§7, ruling 3), and the macOS and Windows sandboxes later.
  - When no sandbox is available, the **ruling-1 per-project trust confirmation** applies
    instead. It does not contain the reads; it makes the user accept them knowingly, or
    blocks custom TeX.
- **What stays readable even inside the sandbox:** the build dir (generated `.tex` files,
  read-only asset copies, imported packages and fonts) and the TeX and font trees granted
  in §7. Those trees are public distribution files.

### 4. Lua and custom TeX without a sandbox

- **No LuaTeX flag contains Lua without breaking fontspec** (E6, E7), and a Lua init
  wrapper can be bypassed (E5). **The OS sandbox (§7) is the only Lua boundary.**
- **The pre-TeX filter still applies:**
  - PF-DOC-006 errors on Lua in injectable preambles (D-21).
  - PF-ENG-001 errors on Lua for xelatex and pdflatex (D-34).
  - LW-159 adds errors for the known E13 embedding forms. This is defence in depth: the
    class is open-ended (E19).
  - Write-then-reread is a PF-DOC-006 warning (D-22, LW-118), and it **does run** (E8).
- **When the sandbox level is `none`,** ruling 1 applies to every engine: custom TeX runs
  only after the per-project trust confirmation. If it is declined, the export of custom TeX
  is blocked. Generated content (texgen output and signed solver presets) needs no
  confirmation. Imported fonts count as untrusted input here (D-38): at level `none`, an
  export or warm-up that loads them needs the same confirmation.
- **The generated-content exemption relies on one condition:** every file argument that
  generated TeX emits (`\includegraphics`, `\input`, font `Path`) is a project-relative
  `assets/...` path whose file is a read-only copy in the build dir, placed by
  `BuildWorkspace.LinkAssets`. `LinkAssets` enforces this: it accepts only `assets/`
  paths, reads them through the project `os.Root`, and never places a symlink
  (`buildws.go`).
  - texgen must never emit an absolute or `../` path. If it ever did, xelatex would embed
    the target (E19).
  - PF-AST-004 is on `main` (LW-043, `fd7bf74`). It reports absolute, rooted and `../`
    `\includegraphics` paths in the AST and in custom TeX
    (`internal/preflight/rule_ast004.go`), so it is a second check on this condition.

### 5. Resource limits

All limits are configurable per profile (ruling 4). Each has a default and a diagnostic.

| Resource | Default | Mechanism | Diagnostic when hit | Evidence |
|---|---|---|---|---|
| Wall time | 120 s per pass, 3 passes at most (I-04) | `ctx` deadline passed to `CommandRunner.Run` (already honoured, kills the tree) | "pass N exceeded T s" | LW-150 tests |
| stdout and stderr | 1 MiB each | existing `cappedBuffer` | log truncated (informational) | runner.go |
| Size of one file | `max(1 GiB, 2 × placed asset bytes)` | `RLIMIT_FSIZE` on Unix (§7 trampoline). It also applies to the PDF and to xdvipdfmx. | exit by `SIGXFSZ` (signal 25, shell exit 153), or a truncated output: "a file exceeded the per-file limit" | E9, E16 |
| TeX-written bytes | 1 GiB, counted over the **baseline** | A Go watchdog records the build dir size after `LinkAssets`, the cache placement and the `.tex` writes (the baseline). Every 500 ms it cancels `ctx` when `size − baseline` is over the budget. Portable, so it also covers Windows and many small files. | "the run wrote more than N bytes" | E9: 273 MB in 5 s |
| Memory | 4 GiB address space | `RLIMIT_AS` on Linux (trampoline). `JOB_OBJECT_LIMIT_PROCESS_MEMORY` on the existing Windows job. None on macOS: the system refuses `RLIMIT_AS` with `EINVAL` (seen on macOS 26 arm64 and macOS 15 Intel), so the run goes on without it and reports no memory limit (LW-290). | LuaTeX `not enough memory`, or `ENOMEM`/abort: "the engine ran out of its memory limit" | E9 |
| Pages | no separate limit | A runaway page loop is bounded by time and bytes. The page count (ADR-0001 #4) is read after the run. | — | — |
| Processes | no `RLIMIT_NPROC` | It is per user, not per tree, so it would affect the user's other programs. | — | — |

How rlimits are applied:

- **`syscall.Setrlimit` in the app:** rejected. It is process-wide, so it would limit the
  app and race with batch exports.
- **`prlimit(2)` after `Start`:** rejected. The child runs unlimited for a moment.
- **The `prlimit` binary:** rejected. It is an external tool.
- **Chosen: a self re-exec trampoline.** It uses the standard library only (E12); see R-4
  and R-5. Windows has no `exec`, so there the limits come from the Job Object that LW-150
  creates.

### 6. luaotfload cache

- **Why the cache matters.** luaotfload stores Lua bytecode (`.luc`) and per-font tables
  in its cache, and loads them in later runs. A run that can write a shared cache can
  persist code into every later run.
- **No sharing with the user's cache.** The user's `~/.texlive20xx/texmf-var` is never
  used.
- **Layering.** The app owns a cache at `<os.UserCacheDir()>/luz-writer/texmf-var`, which
  is **read-only** to user runs. It is layered behind a writable per-run cache:
  `TEXMFVAR=<build>/.texmf-var` and `TEXMFCACHE=<build>/.texmf-var:<app cache>`.
- **Seeding the run cache.** Before each lualatex run, the runner copies `generic/names`
  (the names DB, 1.2 MB here) from the app cache into the per-run cache. luaotfload does
  not read the names DB from a read-only layer (E15). Per-font tables are read from the
  app cache, and new ones are written to the per-run cache, which is discarded with the
  build dir.
- **luaotfload config.** For every lualatex run the runner writes `./luaotfload.conf`
  (mode 0444) in the build dir. It sets `[db]` `location-precedence = texmf` and
  `update-live = false`. With it, a missing font gives a clean fontspec error instead of a
  sandbox crash, and luaotfload never scans the system or home font dirs (E18). A config
  that Lua replaces gives Lua nothing it does not already have.
- **Warm-up.** Only a **trusted warm-up run** fills the app cache, and it never writes the
  published cache directly. As implemented in LW-162 (PR #78, decision D2), it writes a
  staging dir inside the 0700 cache root. A trusted Go step then renames the staging dir
  into place as a read-only entry (0555 dirs, 0444 files), and never replaces an existing
  entry. Landlock grants normal runs the app cache root read-only. That root is the only
  exemption from the "under home" grant filter, and it must not be `/`, home or an ancestor
  of home. The warm-up compiles a document
  that the app generates, which loads the profile's font set (from the solver's font
  choices and the imported fonts). It runs when the cache is missing or that font set
  changes. With CJK fonts a cold build takes about 36 s (E15, review), so doing it outside
  the 120 s pass budget matters.
- **The warm-up runs sandboxed.** It uses the same trampoline, the same derived grants (§7)
  and the same limits as a normal run, because it parses imported, untrusted font files.
  When no OS sandbox is available (level `none`), a warm-up whose font set includes
  imported fonts runs only after the ruling-1 trust confirmation (D-38).
  It differs in two ways only:
  - the app cache is granted read-write and used as `TEXMFVAR`;
  - its `luaotfload.conf` keeps `location-precedence = texmf` but leaves `update-live` at
    its default, so the DB can be built (E18: 5.7 s cold).
  
  The document is generated by the app, so no custom TeX runs with cache write access.

### 7. OS-level sandbox

| Platform | Option | Decision |
|---|---|---|
| Linux | **Landlock** in the trampoline (§5, R-4, R-5) | **The next card after LW-050** (ruling 3). No external binary, no user namespace, standard library only (E12). |
| Linux | bubblewrap | Rejected as the primary mechanism. It is an external binary that would need a register entry, and it needs unprivileged user namespaces, which recent Ubuntu restricts through AppArmor. Its PID namespace would contain `setsid` children (E11). It could be an optional extra later. |
| Linux | seccomp | Later. It adds little on top of Landlock plus `-no-shell-escape`. |
| macOS | `sandbox-exec` with an SBPL profile (deny `file-write*` outside the build dir, deny `network*`, read only the granted trees) | **Later** (follow-up card). Not verified here. MacTeX is TeX Live, so §1, §2, §5 and §6 apply as they are. |
| Windows | AppContainer or a low-integrity token | **Later** (research card). The Job Object limits from §5 apply now. |

The Linux Landlock ruleset:

- **Read and execute (directories):**
  - The engine's binary directory (its real path, for example `/usr/bin`), and the system
    library dirs (`/usr/lib`, `/usr/lib64`, and the real paths of `/lib*`).
  - **The TEXMF trees, derived from the engine (E17).** `EngineProbe` runs
    `kpsewhich -expand-path='$TEXMF'` with the §2 environment and takes each entry, plus
    `TEXMFROOT` (which holds `texmf.cnf`). It resolves each entry with `EvalSymlinks` and
    drops any that do not exist. On Debian this gives `/usr/local/share/texmf`,
    `/etc/texmf`, `/var/lib/texmf`, `/usr/share/texmf`, `/usr/share/texlive/texmf-dist` and
    `/usr/share/texlive`. The trees are not taken from a fixed variable list, which missed
    `/usr/share/texmf` (B5).
  - `/etc/fonts` (fontconfig configuration; xelatex needs it).
- **Filter applied to every derived read grant (B4):**
  - **never** derive a grant from `SELFAUTOPARENT`, `SELFAUTODIR` or any other `SELFAUTO*`
    value (`SELFAUTOPARENT` is `/` on distro TeX). The binary's own directory is granted
    only as itself (above), never its parents;
  - **refuse** `/`, and any path that is an ancestor of (or equal to) the user's home, the
    project, the build dir or the app cache;
  - **drop** any path under the user's home, unless it is the engine's own install root,
    that is, the common prefix of the binary's real path and `TEXMFDIST`, as with
    `~/texlive/2025`;
  - when an entry is refused, it is logged and omitted, never widened.
  
  A refused tree that the engine needs makes the compile fail cleanly. It never makes the
  grant wider.
- **System font dirs are not granted** (`/usr/share/fonts`, `/usr/local/share/fonts`).
  Debian links poppler CMaps from them to paths outside, so luaotfload's scan crashes
  (E18). Instead, luaotfload is told to use TEXMF only (§6), and fonts that are not in
  TEXMF come in through the import mechanism.
- **Read (files):** `/etc/ld.so.cache`, `/dev/null` and `/dev/urandom`, with file-only
  rights.
- **Read (app cache):** the app luaotfload cache, read-only.
- **Read and write, no execute:** the build dir. All rights are granted except
  `MAKE_SYM`, `MAKE_CHAR`, `MAKE_BLOCK`, `MAKE_FIFO` and `MAKE_SOCK`, so Lua cannot create
  a symlink (E14).
- **Network:** TCP bind and connect are denied (ABI ≥ 4).
- **Scoping:** signals and abstract unix sockets (ABI ≥ 6).
- **Older kernels:** the ruleset is downgraded to the rights the kernel's ABI knows, and
  the level reached is reported.

**User fonts and packages** in `~/.local/share/fonts`, `~/.fonts` and `~/texmf` are not
granted and not visible (ruling 2). They come in through the import mechanism (a follow-up
card): the user picks fonts or packages, and they are copied into the project. `LinkAssets`
places them read-only in the build dir.

- **Packages** are found by kpathsea through `.` (the cwd) on the input path.
- **Fonts:** fontconfig does **not** search the cwd, and luaotfload runs with
  `location-precedence = texmf` (§6). So imported fonts are found only when loaded **by
  file name with a path**, for example fontspec `\setmainfont{MyFont-Regular.otf}[Path =
  fonts/]`. The solver and the preamble generator must emit that form for imported fonts,
  never a font family name.

**Fallback.** When no sandbox can be applied (Landlock missing or disabled, macOS,
Windows), the run still applies §1, §2, §3, §5 and §6. The runner reports the level it
reached (`none`, `landlock-fs`, `landlock-fs-net`) in the export diagnostics, and ruling 1
applies when the level is `none`.

### 8. `setsid`-escaping descendants

- Under §1 and §2 the engines start no process that could call `setsid`. TeX and Lua
  command execution are disabled, and `MKTEX*=0` stops kpathsea scripts (E10). The only
  child is xelatex's `sh` → `xdvipdfmx` driver, which stays in the process group.
- Decision: **accept the gap**. Keep the LW-150 process-group and Job Object kill, which
  `WaitDelay` bounds.
- Revisit, with `PR_SET_CHILD_SUBREAPER` in the trampoline or a cgroup, if a future change
  allows any spawning.
- The silent Windows fallback to a direct-child kill must be logged (follow-up).

### 9. Reading results back

- The app (unsandboxed Go) reads the PDF and the `.log`, `.aux` and `.toc` files written
  by an untrusted run. It must not follow a link that the run planted (E14).
- Every read-back goes through the build dir's `*os.Root` and first checks `Lstat`. The
  check accepts only a **regular file**, not a symlink, with **`nlink == 1`**, and a size
  within the limits. Then it opens the file without following links and re-checks the
  opened file with `Stat` (same `dev`/`ino`).
- Copying the PDF to the output path is done from that opened handle.

### 10. Dependencies

There are no new dependencies. The trampoline uses `syscall`, `runtime`, `encoding/binary`
and `unsafe` only. The Landlock syscall numbers (444, 445, 446), the struct layouts and
`O_PATH` (`0x200000` on Linux) are hard-coded constants, because `syscall` lacks them
(E12). `golang.org/x/sys` stays an indirect dependency; importing it directly would need an
ADR-0001 register entry, and this ADR does not propose one.

## Requirements for LW-050 (multi-pass runner)

R-5 and R-11 belong to follow-up cards and are listed after this section.

- **R-1** Run every pass with `ExecRunner`, giving the absolute `EngineStatus.BinaryPath`,
   `dir = BuildWorkspace.Dir`, and exactly the §1 arguments. Never pass `--safer`,
   `--nosocket`, `--no-socket`, `-output-directory` or `-recorder`.
- **R-2** Pass the §2 environment explicitly. This needs a contract change so that
   `CommandRunner` can take an environment (for example `Env []string` on a run options
   struct). When the env is empty, `ExecRunner` must set `cmd.Env` to an **empty, non-nil**
   slice and never inherit.
- **R-3** Never set `TEXMFOUTPUT`. A unit test asserts that the built environment
   contains none of the denied names in §2, even when they are set in the parent.
- **R-4** On Unix, start each pass through the self re-exec trampoline:
   - **Dispatch:** `main()` checks for the hidden argument (for example `__luz-tex-exec`)
     **before `wails.Run`** (`main.go`). The engines package exposes the dispatch function,
     and its tests call it from a `TestMain` hook, so the trampoline can be tested without
     the app binary.
   - **Accidental invocation:** the trampoline refuses to run unless the parent passes a
     marker over an inherited pipe.
   - **In the trampoline, in this order:**
     1. `runtime.LockOSThread()`, called **inside the dispatch function** (not in `init`,
        which would lock the thread for every run of the app) and never unlocked;
     2. apply the §5 rlimits (`RLIMIT_AS`, except on macOS, and `RLIMIT_FSIZE`);
     3. `prctl(PR_SET_NO_NEW_PRIVS, 1)`;
     4. the Landlock hook, which LW-050 leaves empty (R-5);
     5. `syscall.Exec` the engine with the §2 environment.
   - `no_new_privs` and `landlock_restrict_self` are **per-thread**. That is why the thread
     is locked and `exec` runs on that same thread.
- **R-6** Give each pass a configurable `ctx` deadline (120 s by default). Stop after 3
   passes (I-04). Rerun only on "Rerun to get cross-references right" or a change in
   `.aux`/`.toc`.
- **R-7** Run the §5 watchdog on **TeX-written bytes** over the pre-run baseline, and set
   `RLIMIT_FSIZE` from the placed asset size. Both are configurable per profile.
- **R-8** For lualatex, prepare the §6 per-run cache: write the 0444 `./luaotfload.conf`
   (`location-precedence = texmf`, `update-live = false`), seed `generic/names`, layer the
   read-only app cache through `TEXMFCACHE`, and trigger the sandboxed, trusted warm-up when
   the profile's font set is not cached. Never point `TEXMFVAR` at the user's home or at the
   app cache.
- **R-9** Report the sandbox level and the limits applied in the export diagnostics. Apply
   ruling 1 (trust confirmation, for any engine) when the level is `none` and the profile
   has custom TeX or loads imported fonts (D-38), the luaotfload warm-up included.
- **R-10** Map every failure to a clear diagnostic and fail that profile only (the rest of
   the batch goes on, per BLOCK_POLICY). The failures are: a non-zero exit, a timeout, a
   `SIGXFSZ` or truncated output, an out-of-memory error, a watchdog kill, and a read-back
   that §9 refuses. Read back results only as §9 says.

## Requirements for follow-up cards

These are not part of LW-050. The R numbers are kept so that the rest of this ADR can refer
to them.

- **R-5** (the Landlock card, right after LW-050, ruling 3) Fill the R-4 hook with the §7
  ruleset:
  - read grants derived as §7 says (the expanded `$TEXMF` list, through the B4 filter);
  - hard-coded syscall numbers and `O_PATH`;
  - a rule on a regular file gets **file-only rights** (`EXECUTE`, `READ_FILE`,
    `WRITE_FILE`, `TRUNCATE`), because directory bits on a file give `EINVAL`;
  - downgrade by ABI;
  - report the level reached to the parent over the marker pipe;
  - a **self-check**: in the trampoline, after `restrict_self`, opening a known path that is
    not granted must fail, or the level is reported as `none`.
- **R-11** (the probe card, ruling 5) An opt-in test with build tag `texproof`. It replays
  E1, E2, E4, E8, E10, **E13 (all 3 engines)**, the E19 primitives, E14 and **E18 (a missing font gives a
  clean fontspec error)** on the installed engines, with the R-2 environment. When the
  level is `landlock-*`, it also asserts that E5 and E13 are denied, and that no granted
  read path is `/` or an ancestor of home (E17).

## Residual risk after this ADR

- **Without an OS sandbox,** and once the user has given the ruling-1 confirmation:
  - any engine can embed any user-readable file into the PDF (E13, E19), whatever
    PF-DOC-006 catches;
  - lualatex Lua can read and write anything the user can (E5);
  - Lua links can point outside, but §9 refuses to read them back.
- **With Landlock:** Lua and the PDF primitives can read only the granted trees (public
  distribution files, plus the imported fonts and packages in the build dir), and can
  write only inside the build dir. Landlock does not confine file metadata: Lua `lfs.attributes`
  can still learn whether any path exists, with its size and mtime (PR #75 review). File
  contents stay denied. The R-11 probe records this case.
- **CPU:** a run can use up to 3 × the pass time per profile, across the batch pool.
- **Untested here:**
  - malicious font files parsed by luaotfload, XeTeX or xdvipdfmx (contained only by the
    sandbox);
  - xdvipdfmx calling Ghostscript (`rungs`, `-dSAFER`) for EPS;
  - macOS and Windows behaviour.
- **Memory on macOS:** no limit (§5). A defective or hostile document can use the memory of
  the machine until the pass time ends (120 s by default), in each of up to 3 passes, and a
  batch export runs several at once.

## Alternatives considered

- **Rely on PF-DOC-006 only.** Rejected by D-22. E8, E13 and E19 show code running and
  files embedded, and E19 shows that the denylist cannot be completed.
- **`--safer` on lualatex.** Rejected: it breaks fontspec (E6), and `--nosocket` cancels it
  (E7).
- **A Lua init script (`--lua=`) that wraps `io`, `os` and `lfs`.** Rejected: the `debug`
  library and bytecode loading let document Lua undo it (E5).
- **Inherit the parent environment and override a few variables.** Rejected:
  `TEXMFOUTPUT`, `TEXINPUTS` and `PATH` each reopen a hole (E3, E4, E10).
- **Granting the system font dirs to luaotfload.** Rejected: links out of them crash the
  scan (E18). TEXMF-only plus the import mechanism is used instead.
- **A read-only shared luaotfload cache alone.** Rejected: it is fatal (E11), and the names
  DB is not read from a read-only `TEXMFCACHE` layer (E15).
- **bubblewrap as the primary Linux sandbox.** Rejected for now. See §7.
- **Containers or VMs.** Rejected: too heavy for an offline desktop app.

## Consequences

- LW-050 grows by an env-capable runner, the trampoline, the watchdog, the cache seeding
  and the safe read-back. The `CommandRunner` contract changes, through a contract PR.
- Exports no longer see the user's `~/texmf`, personal fonts, **system fonts outside
  TEXMF** (`/usr/share/fonts`), `PATH`, locale or TeX cache. Such packages and fonts need
  the import mechanism, and imported fonts are loaded by file name (§7).
- The first lualatex export for a new font set pays a cold cache build in the trusted
  warm-up (about 16–36 s).
- On Linux, Landlock becomes the real boundary for Lua, for PDF embedding and for fonts.
  macOS and Windows rely on the ruling-1 confirmation until their follow-up cards land.
- If a future feature needs shell escape, external tools or MiKTeX, this ADR must be
  superseded.

### Follow-up cards to propose (names only; not created by this ADR)

1. `[ENGINES] CommandRunner run options with explicit env (contract change for R-2)`
2. `[EXPORTER] Linux Landlock ruleset with derived read grants + self-check in the TeX trampoline (R-5; next card after LW-050, ruling 3)`
3. `[EXPORTER] luaotfload app cache: trusted warm-up per font set and per-run seeding (§6, R-8)`
4. `[EXPORTER] Import mechanism for personal TeX packages and fonts into the project (ruling 2)`
5. `[UI] Per-project "trust this project's TeX" confirmation when unsandboxed (ruling 1, R-9)`
6. `[ENGINES] Windows Job Object limits (memory) + log the silent job fallback`
7. `[EXPORTER] texproof opt-in sandbox probe incl. E13, E18 and the Landlock self-check (R-11; internal/exporter/texsandbox/probe_test.go, ruling 5)`
8. `[EXPORTER] macOS sandbox-exec profile for TeX runs (research + implementation)`
9. `[EXPORTER] Windows AppContainer / low-integrity TeX runs (research)`
10. `[QA] xdvipdfmx/Ghostscript EPS conversion and malicious font files under the sandbox`

LW-159 (PF-DOC-006 errors for the E13 embedding forms) already exists and is not repeated
here. The trampoline (R-4), the watchdog (R-7) and the safe read-back (§9) are part of
LW-050.
