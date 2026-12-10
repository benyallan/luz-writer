# ADR-0002: TeX runtime sandbox (hardening I-04)

- **Status:** Proposed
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
| Process launch | `internal/compiler/engines/runner.go` (LW-029) | `ExecRunner.Run` never uses a shell. It takes an absolute program path, and `LookPath` refuses `ErrDot` and relative results. stdout and stderr are each capped at `DefaultMaxOutputBytes` (1 MiB). It honours `ctx`, and `WaitDelay = 1s`. |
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
- **Out of scope:** a compromised TeX installation, and kernel exploits.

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

With `openin_any=p` the same names are refused by every other read path we tried:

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
pdflatex and xelatex the reread code is plain TeX, so it has no more power than E1 and E2
allow. On lualatex the reread code can be Lua, so it has E5's power. Only an OS sandbox
contains it.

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
**97 `execve`** (`mktexmf`, `mf-nowin`, `mktexdir`, `awk`, `sed`, …). The lookup walks
`PATH` and tries `~/.asdf/bin/mktextfm` and `~/.local/bin/mktextfm` **before**
`/usr/bin/mktextfm`. A user-writable `PATH` entry is therefore an execution vector, even with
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

## Decision

### 1. Engine command line

```
<abs engine path> -no-shell-escape -interaction=nonstopmode -halt-on-error <main>.tex
```

This is unchanged from I-04.

- **Do not pass `--safer`.** It breaks fontspec and luaotfload (E6).
- **Never pass `--nosocket` or `--no-socket`.** They silently cancel `--safer` (E7), and
  sockets cannot be loaded without shell escape anyway (E5).
- Do not pass `-output-directory`. The cwd is the build dir.

### 2. Environment: built from an allowlist, never inherited

The engine gets **only** these variables. Every other variable is dropped, including
`TEXMFOUTPUT` (E4), all `*INPUTS` (`TEXINPUTS`, `BIBINPUTS`, `LUAINPUTS`, …) (E3), `TEXMF*`
other than those listed, `TEXMFCNF`, `LUA_PATH`, `LUA_CPATH`, `KPATHSEA_DEBUG`, `SELFAUTO*`
and the user's `PATH`:

| Variable | Value | Why |
|---|---|---|
| `openout_any` | `p` | E1 |
| `openin_any` | `p` | E2 (the distro default `a` leaks) |
| `shell_escape` | `f` | belt and braces with `-no-shell-escape`; the distro default is `p` |
| `shell_escape_commands` | empty | nothing allowed even if restricted mode is re-enabled |
| `MKTEXTFM`, `MKTEXPK`, `MKTEXMF`, `MKTEXTEX`, `MKTEXFMT` | `0` | no kpathsea script spawning, and no PATH lookup of `mktex*` (E10) |
| `PATH` | the engine's own directory (`filepath.Dir(EngineStatus.BinaryPath)`) | xdvipdfmx and `sh` are invoked by absolute path (E10); no user-writable entries |
| `HOME` (and `USERPROFILE` on Windows) | the build dir | TEXMFHOME, which defaults to `~/texmf`, and Lua `os.getenv("HOME")` point into the build dir (E3, E5); see the accepted choice below |
| `TEXMFVAR`, `TEXMFCACHE`, `TEXMFCONFIG` | `<build dir>/.texmf-var` (a per-run copy of the app cache; see §6) | luaotfload needs a writable cache (E11) |
| `TMPDIR` (Unix), `TMP`, `TEMP` (Windows) | `<build dir>/.tmp` | temp files stay in the build dir |
| `SystemRoot`, `WINDIR` (Windows only) | copied from the parent | needed by Win32 process start |

`TEXMFCNF` stays unset so kpathsea finds the distribution's `texmf.cnf`. A run under
`bwrap --clearenv` with only these variables compiled on all 3 engines (E11, E12).

**Accepted choice (TEXMFHOME):** ☐ (a) isolate it, as above: the user's personal
`~/texmf` packages are not available to exports (recommended) · ☐ (b) set `TEXMFHOME` to
the user's real `~/texmf`. Those packages become readable by bare name (E3) but not
writable.

### 3. Read containment

- `openin_any=p` together with the environment allowlist is the read boundary for **TeX
  primitives** on all 3 engines (E2, E3).
- What stays readable is the build dir (generated `.tex` files and read-only asset copies)
  and the TeX Live and font trees on the kpathsea search path, which are public
  distribution files.
- Lua `io` and `lfs` are **not** covered (E5). They are only contained by §7.

### 4. Lua (lualatex)

- No LuaTeX flag contains Lua without breaking fontspec (E6, E7), and a Lua init wrapper is
  bypassable (E5). The **OS sandbox (§7) is the only Lua boundary**.
- The pre-TeX filter still applies. PF-DOC-006 errors on Lua in injectable preambles
  (D-21). PF-ENG-001 errors on Lua for xelatex and pdflatex (D-34). Write-then-reread Lua is
  a PF-DOC-006 warning (D-22, LW-118) and **does run** (E8).
- Without an OS sandbox, Lua that passes preflight runs with the user's file permissions.

**Accepted choice (lualatex without an OS sandbox):**

- ☐ (A) Run, and show a "not sandboxed" warning in the export diagnostics (status quo).
- ☐ (B) Run generated content only. If the profile uses a custom preamble or user TeX,
  require a one-time per-project "trust this project's TeX" confirmation before the first
  unsandboxed lualatex run (recommended).
- ☐ (C) Refuse lualatex for profiles with custom TeX when no sandbox is available, and
  suggest xelatex.

### 5. Resource limits

| Resource | Limit (default) | Mechanism | Evidence |
|---|---|---|---|
| Wall time | 120 s per pass, 3 passes at most (I-04) | `ctx` deadline passed to `CommandRunner.Run` (already honoured, kills the tree) | LW-150 tests |
| stdout and stderr | 1 MiB each | existing `cappedBuffer` | runner.go |
| Size of one file | 256 MiB | `RLIMIT_FSIZE` on Unix (§7 trampoline) | E9 |
| Build dir total | 1 GiB | a Go watchdog stats the build dir every 500 ms and cancels `ctx` when it is over the limit (portable, and covers many small files and Windows) | E9: 273 MB in 5 s |
| Memory | 4 GiB address space | `RLIMIT_AS` on Linux (trampoline); `JOB_OBJECT_LIMIT_PROCESS_MEMORY` on the existing Windows job; best effort on macOS, where `RLIMIT_AS` is not reliably enforced (unverified) | E9: 2 GiB stops the Lua bomb and fontspec still compiles; 4 GiB leaves room for large books |
| Pages | no separate limit | a runaway page loop is bounded by time and file size. The PDF page count (ADR-0001 #4) is read after the run | — |
| Processes | no `RLIMIT_NPROC` | it is per user, not per tree, so it would affect the user's other programs | — |

How rlimits are applied (options):

- `syscall.Setrlimit` in the app process: rejected. It is process-wide, so it would limit
  Luz Writer itself and race with concurrent batch exports.
- `prlimit(2)` after `Start`: rejected. The child runs unlimited for a moment, and it is
  Linux-only.
- The `prlimit` binary: rejected. It is an external tool and needs a new register entry.
- **Chosen: a self re-exec trampoline.** The app starts `os.Executable()` with a hidden
  argument such as `__luz-tex-exec`. The trampoline sets rlimits (and Landlock, §7) and
  `PR_SET_NO_NEW_PRIVS`, then `syscall.Exec`s the engine. It uses the standard library only
  (E12).
- Windows has no exec. There, limits come from the Job Object that LW-150 already creates.

### 6. luaotfload cache (TEXMFVAR)

- luaotfload stores Lua bytecode (`.luc`) in its cache and loads it in later runs. Whatever
  run can write the cache can **persist code into every later lualatex run**, and with the
  user's default `~/.texlive20xx/texmf-var` also into the user's own TeX use outside
  Luz Writer.
- A read-only cache is fatal (E11).
- Decision: an app-owned cache `<os.UserCacheDir()>/luz-writer/texmf-var` (about 4.9 MB
  here) is **copied into the build dir** for each run (`TEXMFVAR=<build>/.texmf-var`) and
  thrown away with the build dir. Only a trusted warm-up run, which compiles a fixed
  document that the app generates, writes to the app cache. It runs when the cache is
  missing or the font set changes.
- Cost: the first lualatex export after install or a font change takes about 20 s more
  (E11, cold).

### 7. OS-level sandbox

| Platform | Option | Decision |
|---|---|---|
| Linux | **Landlock** in the trampoline (§5): read and exec on the TeX and font trees, `/usr`, `/etc/texmf`, `/etc/fonts`, `/var/lib/texmf` and `/etc/ld.so.cache`; read and write on the build dir only; TCP bind and connect denied (ABI ≥ 4); signal and abstract-socket scoping (ABI ≥ 6); best-effort ABI downgrade. Needs kernel ≥ 5.13 with Landlock enabled. | **Now** (E12). No external binary, no user namespace, standard library only. |
| Linux | bubblewrap | Rejected as the primary mechanism. It is an external binary (it would need a register entry), and it needs unprivileged user namespaces, which recent Ubuntu restricts through AppArmor. Its PID namespace would contain `setsid` children (E11). It could be an optional extra later. |
| Linux | seccomp | Later. It adds little on top of Landlock plus `-no-shell-escape`, and a syscall allowlist for three engines is fragile. |
| macOS | `sandbox-exec` with an SBPL profile (deny `file-write*` outside the build dir, deny `network*`) | **Later** (follow-up card). `sandbox-exec` is deprecated but still ships. Not verified here; MacTeX is TeX Live, so §1, §2 and §5 apply as they are. |
| Windows | AppContainer or a low-integrity token | **Later** (research card). It needs ACL work on the TeX tree and has not been verified with MiKTeX or TeX Live for Windows. The Job Object limits in §5 apply now. |

**Fallback.** When no sandbox can be applied (Landlock missing or disabled, macOS, Windows),
the run still applies §1, §2, §3, §5 and §6. The runner reports the level it reached
(`none`, `landlock-fs`, `landlock-fs-net`) to the export diagnostics. The Lua policy (§4)
applies when the level is `none`.

### 8. `setsid`-escaping descendants

- Under §1 and §2 the engines start no process that could call `setsid`. TeX and Lua
  command execution are disabled, and `MKTEX*=0` stops kpathsea scripts (E10). The only
  child is xelatex's `sh` → `xdvipdfmx` driver, which stays in the process group.
- Decision: **accept the gap**. Keep the LW-150 process-group and Job Object kill, which
  `WaitDelay` bounds.
- Revisit, with `PR_SET_CHILD_SUBREAPER` in the trampoline or a cgroup, if a future change
  allows any spawning (shell escape, a new external tool).
- The silent Windows fallback to a direct-child kill should be logged (follow-up).

### 9. Dependencies

There are no new dependencies. The trampoline uses `syscall` only (E12).
`golang.org/x/sys` is already in `go.mod` as an indirect dependency (v0.30.0). Importing
it directly for Landlock constants would need an ADR-0001 register entry; this ADR does not
propose one.

## Requirements for LW-050 (multi-pass runner)

1. **R-1** Run every pass with `ExecRunner`, giving the absolute `EngineStatus.BinaryPath`,
   `dir = BuildWorkspace.Dir`, and exactly the §1 arguments. Never pass `--safer`,
   `--nosocket`, `--no-socket` or `-output-directory`.
2. **R-2** Pass the §2 environment explicitly. This needs a contract change: a way for
   `CommandRunner` to take an environment (for example an `Env []string` on a run
   options struct, or a new method). When the env is empty, `ExecRunner` must set
   `cmd.Env` to an **empty, non-nil** slice, never inherit.
3. **R-3** Never set `TEXMFOUTPUT`. A unit test asserts that the built environment has
   none of the denied names in §2, even when they are set in the parent process.
4. **R-4** Start each pass through the §5 trampoline on Unix. It sets `RLIMIT_AS = 4 GiB`
   and `RLIMIT_FSIZE = 256 MiB`, sets `PR_SET_NO_NEW_PRIVS` on Linux, then `exec`s the
   engine. Landlock is added to the same trampoline by its follow-up card. The trampoline's
   hidden argument must be refused unless the parent passes it a marker over an inherited
   pipe, so a user cannot invoke it by accident.
5. **R-5** Give each pass a 120 s `ctx` deadline. Stop after 3 passes (I-04). Rerun only on
   "Rerun to get cross-references right" or a change in `.aux`/`.toc`.
6. **R-6** Run a build-dir size watchdog (1 GiB total) that cancels the pass when the dir is
   over the limit.
7. **R-7** Copy the app luaotfload cache into the build dir for lualatex runs (§6). Never
   point `TEXMFVAR` at the user's home or at the shared app cache.
8. **R-8** Report the sandbox level and the limits that were applied in the export
   diagnostics, and apply the accepted §4 Lua policy when the level is `none`.
9. **R-9** Treat any pass that ends with a non-zero exit, a timeout, a limit kill or a
   watchdog kill as a failed export of that profile. Other profiles in the batch go on
   (BLOCK_POLICY).
10. **R-10** Add an opt-in test (build tag `texproof`) that replays E1, E2, E4, E8 and E10
    on the installed engines with the R-2 environment and asserts the same results.

## Residual risk after this ADR

- **Without an OS sandbox,** lualatex Lua that passes preflight, for example through aux
  write-then-reread, can read and write anything the user can (E5, E8). The §4 policy is
  the only control.
- **With Landlock,** Lua can still read the granted system trees (public files) and write
  inside the build dir, including dotfiles there. Nothing outside it is touched.
- **CPU:** a run can use up to 3 × 120 s per profile, across the batch pool.
- xelatex's `xdvipdfmx` can call Ghostscript (`rungs`, with `-dSAFER` in `dvipdfmx.cfg`) to
  convert EPS images. This was not tested here.
- **Unverified:** macOS and Windows behaviour (MiKTeX does not read kpathsea variables), and
  `RLIMIT_AS` enforcement on macOS.

## Alternatives considered

- **Rely on PF-DOC-006 only.** Rejected by D-22. E8 shows staged code running.
- **`--safer` on lualatex.** Rejected: it breaks fontspec (E6), and it is cancelled by
  `--nosocket` (E7).
- **A Lua init script (`--lua=`) that wraps `io`, `os` and `lfs`.** Rejected: the `debug`
  library and bytecode loading let document Lua undo it (E5).
- **Inherit the parent environment and override a few variables.** Rejected:
  `TEXMFOUTPUT`, `TEXINPUTS` and `PATH` each reopen a hole (E3, E4, E10). An allowlist is
  closed by default.
- **bubblewrap as the primary Linux sandbox.** Rejected for now. See §7.
- **Containers or VMs.** Rejected: too heavy for an offline desktop app.

## Consequences

- LW-050 grows by an env-capable runner, a trampoline, a watchdog and cache copying. The
  `CommandRunner` contract changes, through a contract PR.
- The first lualatex export pays a one-time cache build of about 20 s.
- Exports no longer see the user's personal `~/texmf` (if option (a) is accepted), the
  user's `PATH`, or the user's TeX cache.
- Linux gets a real Lua boundary. macOS and Windows depend on the §4 policy until their
  follow-up cards land.
- If a future feature needs shell escape or external tools, this ADR must be superseded.

### Follow-up cards to propose (names only; not created by this ADR)

1. `[ENGINES] CommandRunner run options with explicit env (contract change for R-2)`
2. `[EXPORTER] TeX exec trampoline: rlimits + no_new_privs (R-4)`. This may be folded into
   LW-050.
3. `[EXPORTER] Linux Landlock ruleset in the TeX trampoline (§7)`
4. `[EXPORTER] Build-dir size watchdog (R-6)`. This may be folded into LW-050.
5. `[EXPORTER] luaotfload app cache: trusted warm-up and per-run copy (§6, R-7)`
6. `[ENGINES] Windows Job Object limits (memory, active processes) + log the silent job fallback`
7. `[EXPORTER] texproof opt-in probe test for the sandbox (R-10; internal/exporter/texsandbox/probe_test.go)`
8. `[UI] Lua-without-sandbox policy UX (depends on the §4 accepted choice)`
9. `[EXPORTER] macOS sandbox-exec profile for TeX runs (research + implementation)`
10. `[EXPORTER] Windows AppContainer / low-integrity TeX runs (research)`
11. `[QA] xdvipdfmx/Ghostscript EPS conversion under the sandbox`
