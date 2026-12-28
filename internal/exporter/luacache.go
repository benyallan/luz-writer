package exporter

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/benyallan/luz-writer/internal/compiler/engines"

	"github.com/benyallan/luz-writer/internal/platform/fsutil"
)

// This file implements the luaotfload app cache of ADR-0002 §6 (LW-162, E15, E18).
//
// The app owns a cache root, by default <os.UserCacheDir()>/luz-writer/texmf-var, with one entry
// per font set: <root>/<key>, a complete luaotfload cache (luatex-cache/generic/names and
// luatex-cache/generic/fonts/otl). Only a warm-up run writes it. A normal lualatex run sees its
// entry read-only, as the second TEXMFCACHE layer behind the writable per-run cache
// <build>/.texmf-var, and gets a copy of the names database seeded into the per-run cache,
// because luaotfload does not read the names database from a read-only layer (E15).
//
// The warm-up is a RunTex of a document the app generates, which loads the font set. It runs in
// a build workspace inside the cache root (<root>/build/warmup-<run id>), through the same
// trampoline, environment, Landlock grants and limits as a normal run, so its only writable
// directory is its own staging dir inside the app cache. Its per-run cache becomes the entry by
// a rename, after the parent checked that it holds only directories and regular files, and is
// then made read-only.
//
// LW-177 adds the cache's upkeep:
//   - Invalidation. A warm-up that reports a font name of the set as missing publishes no
//     entry, so a later export warms up again and finds a font installed meanwhile, instead of
//     being stuck with a names database that lacks it under update-live = false.
//   - Sealing before publishing. The staged cache is moved next to the entries
//     (<root>/.stage-<random>), made read-only there, top directory included, and only then
//     renamed to <root>/<key>. An entry found writable is discarded and warmed up again,
//     because what was written into it while it was writable cannot be trusted. Where the
//     system does not rename a read-only directory (macOS 15, LW-292), only the top directory
//     is writable during the rename and is sealed right after it; a crash in between leaves
//     such a writable entry, which the next run discards. See renameLuaEntry.
//   - Eviction. Every use of an entry sets its mtime (the last-use time, later for a run that
//     may outlast the in-use grace, see touchLuaEntry). After a publish,
//     the least recently used entries beyond MaxEntries are removed, but never one used within
//     the in-use grace, which is far longer than a TeX run: a concurrent export in this or
//     another process touches its entry before it checks it, seeds it and runs. Removal first
//     renames the entry to a tomb (<root>/.evict-<random>), atomically, and puts it back when
//     its mtime shows it was claimed meanwhile.
//   - Orphans. Warm-up workspaces (<root>/build/warmup-*) and stage dirs older than the orphan
//     age, and tombs, are removed when the cache is opened and after each publish.
//   - The root is tightened to 0700 when it already exists with wider permissions.

const (
	// luaCacheAppDir and luaCacheVarDir name the default root under os.UserCacheDir (ADR-0002
	// §6). The engines package grants this same path under home (appCacheExemptDir).
	luaCacheAppDir = "luz-writer"
	luaCacheVarDir = "texmf-var"
	// luaCacheKeyVersion changes every key when the entry layout or the warm-up changes.
	luaCacheKeyVersion = "lw177-v1"
	// luaWarmupProfile is the profile id of warm-up workspaces.
	luaWarmupProfile = "warmup"
	// luaCacheDirPerm is the mode of the cache root.
	luaCacheDirPerm fs.FileMode = 0o700
	// luaEntryDirPerm and luaEntryFilePerm make a published entry read-only.
	luaEntryDirPerm  fs.FileMode = 0o555
	luaEntryFilePerm fs.FileMode = 0o444
	// luaEntryMovePerm is the mode of the top directory of an entry while renameLuaEntry moves
	// it on a system that does not rename a read-only directory.
	luaEntryMovePerm fs.FileMode = 0o700
	// maxLuaFontBytes bounds one imported font file of a font set.
	maxLuaFontBytes = 256 << 20
	// maxLuaNamesBytes bounds one file of the names database the runner seeds.
	maxLuaNamesBytes = 256 << 20
	// DefaultLuaCacheMaxEntries is the entry cap used when LuaCache.MaxEntries is 0.
	DefaultLuaCacheMaxEntries = 16
	// defaultLuaInUseGrace is how long after its last use an entry cannot be evicted. A TeX run
	// touches its entry before it starts, and with the default limits a run ends far sooner
	// than this. A run with a longer time limit adds the difference (touchLuaEntry).
	defaultLuaInUseGrace = time.Hour
	// maxLuaClaim bounds that difference, so that a time limit that means "none" gives a date
	// every file system can store.
	maxLuaClaim = 30 * 24 * time.Hour
	// defaultLuaOrphanAge is the age after which a warm-up workspace or a stage dir counts as
	// left by a crashed process.
	defaultLuaOrphanAge = 24 * time.Hour
	// luaStagePrefix and luaTombPrefix name the sealing and eviction dirs in the root. They
	// never look like an entry (32 hex characters).
	luaStagePrefix = ".stage-"
	luaTombPrefix  = ".evict-"
	// luaWarmupMissingMarker is what the warm-up document writes to its log for a font name of
	// the set that does not exist. The document spells it with \detokenize, so the source line
	// echoed in an error context does not contain it.
	luaWarmupMissingMarker = "LUZ-WARMUP-MISSING-FONT"
	// luaSeedRetries and luaSeedRetryDelay cover an entry briefly moved to a tomb and put back
	// by an eviction that lost the race with this run's claim.
	luaSeedRetries    = 3
	luaSeedRetryDelay = 20 * time.Millisecond
	// luaVersionTimeout bounds the search for luaotfload.sty, and maxLuaVersionBytes how much of
	// it is read; its version is near the top.
	luaVersionTimeout  = 10 * time.Second
	maxLuaVersionBytes = 64 << 10
)

// errLuaFontMissing is returned by a warm-up whose font set names a font that does not exist.
var errLuaFontMissing = errors.New("a font name of the set does not exist; the entry is not published")

// luaNamesDir is the names database directory inside a luaotfload cache (TEXMFVAR).
var luaNamesDir = path.Join("luatex-cache", "generic", "names")

// luaNamesDBFiles are the names database files; an entry is complete when one of them exists.
var luaNamesDBFiles = []string{"luaotfload-names.luc.gz", "luaotfload-names.lua.gz"}

// luaotfloadSeededConfData is the luaotfload.conf of a lualatex run whose names database was
// seeded from the app cache (ADR-0002 §6): TEXMF trees only, and no live database update, so a
// missing font is a clean fontspec error (E18).
const luaotfloadSeededConfData = "[db]\nlocation-precedence = texmf\nupdate-live = false\n"

// ErrLuaFontSet is returned for a font set that cannot be loaded safely by a warm-up document.
var ErrLuaFontSet = errors.New("exporter: invalid lua font set")

// luaFontNameRE is what a font name or an imported font's base name may contain. It keeps the
// generated warm-up TeX free of TeX special characters.
var luaFontNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._+-]{0,127}$`)

// luaotfloadVersionRE matches the date and version that luaotfload.sty declares.
var luaotfloadVersionRE = regexp.MustCompile(`\\ProvidesPackage\{luaotfload\}%?\s*\[([^\]]+)\]`)

// luaFontFileExts are the imported font types a warm-up loads.
var luaFontFileExts = []string{".otf", ".ttf", ".otc", ".ttc"}

// LuaFontSet is the font set of a profile (ADR-0002 §6): what a lualatex warm-up loads.
type LuaFontSet struct {
	// Names are the fontspec font names of the solver's font choices, as \setmainfont takes
	// them (for example "TeX Gyre Pagella").
	Names []string
	// Files are the imported font files, as slash-separated paths relative to the build
	// directory where they were placed (for example "assets/fonts/Inter.otf").
	Files []string
}

// LuaCache is the app luaotfload cache. It is safe for concurrent use, also by several
// processes: warm-ups of one font set are serialized in a process, a warm-up publishes its
// entry with a rename that never replaces an existing entry, and eviction spares every entry
// used within the in-use grace.
type LuaCache struct {
	// Root is the resolved, absolute cache root.
	Root string
	// MaxEntries caps the number of entries kept after a publish; 0 means
	// DefaultLuaCacheMaxEntries. Entries in use (see the in-use grace) are never evicted, so
	// the cache can exceed the cap while more font sets than that are in use at once.
	MaxEntries int

	// inUseGrace and orphanAge override the defaults in tests.
	inUseGrace time.Duration
	orphanAge  time.Duration
	// rename replaces os.Rename and fsutil.Rename in tests, for the moves of whole entries.
	rename func(oldpath, newpath string) error

	locks sync.Map // key -> *sync.Mutex
}

// AppLuaCacheDir returns the default cache root, <os.UserCacheDir()>/luz-writer/texmf-var.
func AppLuaCacheDir() (string, error) {
	d, err := os.UserCacheDir()
	if err != nil {
		return "", fmt.Errorf("exporter: lua cache: %w", err)
	}
	return filepath.Join(d, luaCacheAppDir, luaCacheVarDir), nil
}

// DefaultLuaCache opens the cache at AppLuaCacheDir.
func DefaultLuaCache() (*LuaCache, error) {
	d, err := AppLuaCacheDir()
	if err != nil {
		return nil, err
	}
	return NewLuaCache(d)
}

// NewLuaCache creates root (mode 0700) when missing, tightens an existing root to 0700, removes
// what crashed warm-ups left behind and returns the cache there. root must be an absolute path.
func NewLuaCache(root string) (*LuaCache, error) {
	if !filepath.IsAbs(root) {
		return nil, fmt.Errorf("exporter: lua cache: root %q is not absolute", root)
	}
	if err := os.MkdirAll(root, luaCacheDirPerm); err != nil {
		return nil, fmt.Errorf("exporter: lua cache: %w", err)
	}
	r, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, fmt.Errorf("exporter: lua cache: %w", err)
	}
	info, err := os.Stat(r)
	if err != nil || !info.IsDir() {
		return nil, fmt.Errorf("exporter: lua cache: root %s is not a directory", r)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != luaCacheDirPerm {
		if err := os.Chmod(r, luaCacheDirPerm); err != nil {
			return nil, fmt.Errorf("exporter: lua cache: tighten root %s to %v: %w", r, luaCacheDirPerm, err)
		}
	}
	c := &LuaCache{Root: r}
	c.removeOrphans()
	return c, nil
}

func (c *LuaCache) grace() time.Duration {
	if c.inUseGrace > 0 {
		return c.inUseGrace
	}
	return defaultLuaInUseGrace
}

func (c *LuaCache) orphanAfter() time.Duration {
	if c.orphanAge > 0 {
		return c.orphanAge
	}
	return defaultLuaOrphanAge
}

func (c *LuaCache) maxEntries() int {
	if c.MaxEntries > 0 {
		return c.MaxEntries
	}
	return DefaultLuaCacheMaxEntries
}

// move moves an entry, a stage or a tomb in the root (renameLuaEntry). With retry it rides out
// the short locks of Windows (fsutil.Rename).
func (c *LuaCache) move(from, to string, retry bool) error {
	rename := os.Rename
	if retry {
		rename = fsutil.Rename
	}
	if c.rename != nil {
		rename = c.rename
	}
	return renameLuaEntry(rename, from, to)
}

// checkLuaFontSet validates set for the warm-up document.
func checkLuaFontSet(set LuaFontSet) error {
	for _, n := range set.Names {
		if !luaFontNameRE.MatchString(n) {
			return fmt.Errorf("%w: font name %q", ErrLuaFontSet, n)
		}
	}
	for _, f := range set.Files {
		if !filepath.IsLocal(filepath.FromSlash(f)) || strings.Contains(f, "\\") || path.Clean(f) != f {
			return fmt.Errorf("%w: font file %q is not a clean relative path", ErrLuaFontSet, f)
		}
		for _, seg := range strings.Split(f, "/") {
			if err := checkSegment(seg); err != nil || !luaFontNameRE.MatchString(seg) {
				return fmt.Errorf("%w: font file %q", ErrLuaFontSet, f)
			}
		}
		if !slices.Contains(luaFontFileExts, strings.ToLower(path.Ext(f))) {
			return fmt.Errorf("%w: font file %q is not .otf, .ttf, .otc or .ttc", ErrLuaFontSet, f)
		}
	}
	return nil
}

// luaotfloadVersion returns the date and version of the luaotfload that the engine at binary loads,
// or "" when they cannot be told. It asks the kpsewhich next to binary, in the cache root, so that
// no file of the project is taken for luaotfload.
func (c *LuaCache) luaotfloadVersion(ctx context.Context, r engines.EnvRunner, binary string) string {
	kpse := filepath.Join(filepath.Dir(binary), "kpsewhich")
	if runtime.GOOS == "windows" {
		kpse += ".exe"
	}
	if _, err := os.Stat(kpse); err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, luaVersionTimeout)
	defer cancel()
	run := engines.RunOptions{Dir: c.Root, Env: engines.TexEnv(binary, c.Root, "", runtime.GOOS, os.Getenv)}
	out, _, err := r.RunWith(ctx, run, kpse, "--progname=lualatex", "luaotfload.sty")
	if err != nil {
		slog.Warn("exporter: find luaotfload for the cache key", "err", err)
		return ""
	}
	f, err := os.Open(strings.TrimSpace(string(out)))
	if err != nil {
		slog.Warn("exporter: read the luaotfload version for the cache key", "err", err)
		return ""
	}
	defer f.Close()
	src, err := io.ReadAll(io.LimitReader(f, maxLuaVersionBytes))
	if err != nil {
		slog.Warn("exporter: read the luaotfload version for the cache key", "err", err)
		return ""
	}
	m := luaotfloadVersionRE.FindSubmatch(src)
	if m == nil {
		slog.Warn("exporter: luaotfload.sty declares no version for the cache key", "file", f.Name())
		return ""
	}
	return string(m[1])
}

// luaCacheKey identifies the entry of set for the engine at binary: the engine's real path,
// size and modification time (a TeX update changes the key), the luaotfload version, which can
// change on its own (LW-184), the sorted font names, and the sorted imported font files with the
// SHA-256 of their content, read from wsRoot.
func luaCacheKey(binary, luaotfload string, wsRoot *os.Root, set LuaFontSet) (string, error) {
	real, err := filepath.EvalSymlinks(binary)
	if err != nil {
		return "", err
	}
	st, err := os.Stat(real)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%d\x00%d\x00%s\x00", luaCacheKeyVersion, real, st.Size(), st.ModTime().UnixNano(), luaotfload)
	names := slices.Clone(set.Names)
	slices.Sort(names)
	for _, n := range slices.Compact(names) {
		fmt.Fprintf(h, "n\x00%s\x00", n)
	}
	files := slices.Clone(set.Files)
	slices.Sort(files)
	for _, f := range slices.Compact(files) {
		sum, err := hashFontFile(wsRoot, f)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "f\x00%s\x00%x\x00", f, sum)
	}
	return hex.EncodeToString(h.Sum(nil))[:32], nil
}

// hashFontFile hashes an imported font in wsRoot under the §9 checks.
func hashFontFile(wsRoot *os.Root, name string) ([]byte, error) {
	f, _, err := openReadBack(wsRoot, filepath.FromSlash(name), maxLuaFontBytes)
	if err != nil {
		return nil, fmt.Errorf("%w: font file %q: %w", ErrLuaFontSet, name, err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return nil, err
	}
	return h.Sum(nil), nil
}

// lock returns the mutex of key.
func (c *LuaCache) lock(key string) *sync.Mutex {
	m, _ := c.locks.LoadOrStore(key, &sync.Mutex{})
	return m.(*sync.Mutex)
}

// entryFor returns the entry of the font set of opts, warming it up first when it is missing.
// ok is false when no entry could be made (the warm-up failed); the run then goes on with a
// cold per-run cache, as without an app cache. Only a cancelled ctx and an invalid font set
// are errors.
func (c *LuaCache) entryFor(ctx context.Context, r engines.EnvRunner, binary string, wsRoot *os.Root, opts TexRunOptions) (entry string, ok bool, err error) {
	if err := checkLuaFontSet(opts.FontSet); err != nil {
		return "", false, err
	}
	key, err := luaCacheKey(binary, c.luaotfloadVersion(ctx, r, binary), wsRoot, opts.FontSet)
	if err != nil {
		return "", false, fmt.Errorf("exporter: lua cache key: %w", err)
	}
	entry = filepath.Join(c.Root, key)
	mu := c.lock(key)
	mu.Lock()
	defer mu.Unlock()
	// Claim before checking: an eviction spares an entry touched within the in-use grace.
	touchLuaEntry(entry, opts)
	if luaEntryReady(entry) {
		if waitLuaEntrySealed(entry) {
			return entry, true, nil
		}
		slog.Warn("exporter: luaotfload cache entry is writable; discarding it", "entry", entry)
		if err := c.bury(entry, false); err != nil && !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("exporter: discard the writable luaotfload cache entry", "entry", entry, "err", err)
			return "", false, nil
		}
	}
	if err := c.warmUp(ctx, r, binary, wsRoot, entry, opts); err != nil {
		if ctx.Err() != nil {
			return "", false, fmt.Errorf("exporter: lua cache warm-up cancelled: %w", context.Cause(ctx))
		}
		if errors.Is(err, errLuaFontMissing) {
			slog.Info("exporter: luaotfload warm-up found a missing font; running with a cold per-run cache", "entry", entry)
		} else {
			slog.Warn("exporter: luaotfload warm-up failed; running with a cold per-run cache", "entry", entry, "err", err)
		}
		return "", false, nil
	}
	touchLuaEntry(entry, opts)
	c.evict(key)
	c.removeOrphans()
	return entry, luaEntryReady(entry) && luaEntrySealed(entry), nil
}

// touchLuaEntry sets the mtime of entry to its last-use time, which eviction reads: now, plus what
// a run with opts may take beyond one with the default limits (luaClaim). The claim is on the entry
// itself, so an eviction by another process, or for a run with other limits, spares it too. The
// owner may set the times of a read-only directory. An error (no entry yet) is ignored.
//
// A later time already there is the claim of a longer run, which stays (LW-318). One beyond
// maxLuaClaim is no claim, but the mark of a clock that was wrong, and is replaced.
func touchLuaEntry(entry string, opts TexRunOptions) {
	now := time.Now()
	used := now.Add(luaClaim(opts))
	if info, err := os.Lstat(entry); err == nil {
		if t := info.ModTime(); t.After(used) && !t.After(now.Add(maxLuaClaim)) {
			return
		}
	}
	_ = os.Chtimes(entry, used, used)
}

// luaClaim is how much longer than a run with the default limits a run with opts may take, at
// most maxLuaClaim. It is 0 for a run with shorter limits.
func luaClaim(opts TexRunOptions) time.Duration {
	lim := resolveTexLimits(opts, 0)
	extra := max(lim.PassTimeout-DefaultTexPassTimeout, 0)
	return min(extra, maxLuaClaim/time.Duration(lim.MaxPasses)) * time.Duration(lim.MaxPasses)
}

// waitLuaEntrySealed is luaEntrySealed, but it gives another process that is moving the entry
// (renameLuaEntry) a moment to seal it.
func waitLuaEntrySealed(entry string) bool {
	for i := range luaSeedRetries {
		if luaEntrySealed(entry) {
			return true
		}
		if i < luaSeedRetries-1 {
			time.Sleep(luaSeedRetryDelay)
		}
	}
	return false
}

// luaEntrySealed reports whether the top directory of entry is read-only. Publishing makes the
// whole tree read-only, deepest first, before the rename, and renameLuaEntry unseals only the
// top directory, so a read-only top means a sealed tree. Windows has no directory modes, and its
// runs are not given the entry writable.
func luaEntrySealed(entry string) bool {
	if runtime.GOOS == "windows" {
		return true
	}
	info, err := os.Lstat(entry)
	return err == nil && info.Mode().Perm() == luaEntryDirPerm
}

// renameLuaEntry moves the sealed entry (or stage, or tomb) from to to with rename. macOS 15
// refuses to rename a directory without write permission, also inside the same parent (LW-292).
// Only after such a refusal is the top directory made writable by its owner for the rename; it is
// sealed again right after it, wherever it is then. The tree below it stays read-only all the
// time. Windows has no directory modes, and its refusals have other causes (fsutil.IsInUse).
func renameLuaEntry(rename func(oldpath, newpath string) error, from, to string) error {
	err := rename(from, to)
	if err == nil || runtime.GOOS == "windows" || !errors.Is(err, fs.ErrPermission) || !luaEntrySealed(from) {
		return err
	}
	if cerr := os.Chmod(from, luaEntryMovePerm); cerr != nil {
		return errors.Join(err, cerr)
	}
	if err := rename(from, to); err != nil {
		return errors.Join(err, os.Chmod(from, luaEntryDirPerm))
	}
	return os.Chmod(to, luaEntryDirPerm)
}

// bury removes the entry at p: it renames it to a tomb in the root (atomic, so a concurrent run
// sees either the whole entry or none), and then deletes the tomb. With spareInUse, a tomb whose
// mtime shows that a run claimed it meanwhile is put back instead, and bury reports
// errLuaEntryInUse. The first rename is not retried: on Windows it fails while a run reads the
// entry, which must then stay, and the next export tries again.
func (c *LuaCache) bury(p string, spareInUse bool) error {
	tomb := filepath.Join(c.Root, luaTombPrefix+rand.Text())
	if err := c.move(p, tomb, false); err != nil {
		return err
	}
	if spareInUse {
		if info, err := os.Lstat(tomb); err == nil && time.Since(info.ModTime()) < c.grace() {
			if err := c.move(tomb, p, true); err == nil {
				return errLuaEntryInUse
			}
			// A new entry was published at p meanwhile; the tomb is a duplicate.
		}
	}
	return removeLuaTree(tomb)
}

// errLuaEntryInUse is returned by bury for an entry that was claimed while it was being evicted.
var errLuaEntryInUse = errors.New("the entry was claimed by a run")

// removeLuaTree makes dir writable again and removes it.
func removeLuaTree(dir string) error {
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(p, 0o700)
		}
		return nil
	})
	return os.RemoveAll(dir)
}

// isLuaEntryName reports whether name is an entry name: 32 lowercase hex characters.
func isLuaEntryName(name string) bool {
	return len(name) == 32 && strings.Trim(name, "0123456789abcdef") == ""
}

// evict removes the least recently used entries beyond the cap, never keep and never an entry
// used within the in-use grace. Errors are logged; eviction is best effort.
func (c *LuaCache) evict(keep string) {
	ents, err := os.ReadDir(c.Root)
	if err != nil {
		slog.Warn("exporter: luaotfload cache eviction", "root", c.Root, "err", err)
		return
	}
	type cand struct {
		name string
		used time.Time
	}
	var cands []cand
	for _, e := range ents {
		if !e.IsDir() || !isLuaEntryName(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		cands = append(cands, cand{e.Name(), info.ModTime()})
	}
	excess := len(cands) - c.maxEntries()
	if excess <= 0 {
		return
	}
	slices.SortFunc(cands, func(a, b cand) int { return a.used.Compare(b.used) })
	for _, e := range cands {
		if excess <= 0 {
			break
		}
		if e.name == keep || time.Since(e.used) < c.grace() {
			continue
		}
		switch err := c.bury(filepath.Join(c.Root, e.name), true); {
		case err == nil:
			excess--
		case errors.Is(err, errLuaEntryInUse), errors.Is(err, fs.ErrNotExist):
		default:
			slog.Warn("exporter: evict a luaotfload cache entry", "entry", e.name, "err", err)
		}
	}
}

// removeOrphans removes warm-up workspaces and stage dirs older than the orphan age, which
// crashed processes left, and tombs whose entry was not claimed within the in-use grace.
// Errors are logged; the cleanup is best effort.
func (c *LuaCache) removeOrphans() {
	sweep := func(dir, prefix string, age time.Duration) {
		ents, err := os.ReadDir(dir)
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				slog.Warn("exporter: luaotfload cache cleanup", "dir", dir, "err", err)
			}
			return
		}
		for _, e := range ents {
			if !e.IsDir() || !strings.HasPrefix(e.Name(), prefix) {
				continue
			}
			info, err := e.Info()
			if err != nil || time.Since(info.ModTime()) < age {
				continue
			}
			p := filepath.Join(dir, e.Name())
			if err := removeLuaTree(p); err != nil {
				slog.Warn("exporter: remove a luaotfload cache orphan", "dir", p, "err", err)
			}
		}
	}
	sweep(filepath.Join(c.Root, buildDirName), luaWarmupProfile+"-", c.orphanAfter())
	sweep(c.Root, luaStagePrefix, c.orphanAfter())
	sweep(c.Root, luaTombPrefix, c.grace())
}

// luaEntryReady reports whether entry is a real directory (not a link) holding a names database.
func luaEntryReady(entry string) bool {
	if info, err := os.Lstat(entry); err != nil || !info.IsDir() {
		return false
	}
	for _, name := range luaNamesDBFiles {
		if info, err := os.Lstat(filepath.Join(entry, filepath.FromSlash(luaNamesDir), name)); err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}

// luaWarmupTeX is the generated warm-up document of set. It loads Latin Modern (the fontspec
// default), and every font of set in its four shapes. A font name that does not exist is
// skipped and reported in the log with luaWarmupMissingMarker; the warm-up then publishes no
// entry (LW-177), so a font installed later is found by the next warm-up.
func luaWarmupTeX(set LuaFontSet) string {
	var b strings.Builder
	b.WriteString("\\documentclass{article}\n\\usepackage{fontspec}\n")
	b.WriteString("\\newcommand\\luzshapes{x\\textbf{x}\\textit{x}\\textbf{\\textit{x}}\\par}\n")
	b.WriteString("\\newcommand\\luzmissing{\\typeout{LUZ-WARMUP-\\detokenize{MISSING}-FONT}}\n")
	b.WriteString("\\begin{document}\n\\luzshapes\n")
	names := slices.Clone(set.Names)
	slices.Sort(names)
	for _, n := range slices.Compact(names) {
		fmt.Fprintf(&b, "\\IfFontExistsTF{%s}{{\\fontspec{%s}\\luzshapes}}{\\luzmissing}\n", n, n)
	}
	files := slices.Clone(set.Files)
	slices.Sort(files)
	for _, f := range slices.Compact(files) {
		dir, base := path.Split(f)
		if dir == "" {
			dir = "./"
		}
		fmt.Fprintf(&b, "{\\fontspec{%s}[Path=%s]\\luzshapes}\n", base, dir)
	}
	b.WriteString("\\end{document}\n")
	return b.String()
}

// warmUp builds entry with a sandboxed run of the warm-up document in a workspace inside the
// cache root, and publishes the run's cache as entry.
func (c *LuaCache) warmUp(ctx context.Context, r engines.EnvRunner, binary string, wsRoot *os.Root, entry string, opts TexRunOptions) (err error) {
	ws, err := NewBuildWorkspace(c.Root, luaWarmupProfile)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := ws.Cleanup(); err == nil && cerr != nil {
			slog.Warn("exporter: remove the luaotfload warm-up workspace", "dir", ws.Dir, "err", cerr)
		}
	}()
	for _, f := range opts.FontSet.Files {
		if err := copyFontFile(wsRoot, ws, f); err != nil {
			return err
		}
	}
	if err := ws.WriteFile("main.tex", []byte(luaWarmupTeX(opts.FontSet))); err != nil {
		return err
	}
	// The same limits as the run. The document is the app's, but the imported fonts are not, so
	// they need the trust confirmation at level none as in any run (D-38).
	warm := opts
	warm.LuaCache = nil
	warm.HasImportedFonts = opts.hasImportedFonts()
	warm.FontSet = LuaFontSet{}
	warm.HasCustomTeX = false
	res, err := RunTex(ctx, r, binary, ws, "main.tex", warm)
	if err != nil {
		return err
	}
	if strings.Contains(res.Log, luaWarmupMissingMarker) {
		return errLuaFontMissing
	}
	return c.publish(filepath.Join(ws.Dir, texVarDirName), entry)
}

// copyFontFile copies an imported font from wsRoot into the warm-up workspace at the same path.
func copyFontFile(wsRoot *os.Root, ws *BuildWorkspace, name string) error {
	f, _, err := openReadBack(wsRoot, filepath.FromSlash(name), maxLuaFontBytes)
	if err != nil {
		return fmt.Errorf("%w: font file %q: %w", ErrLuaFontSet, name, err)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxLuaFontBytes+1))
	if err != nil {
		return err
	}
	return ws.WriteFile(name, data) // slash-separated, as WriteFile requires
}

// publish publishes the warm-up cache src as entry, after checking that src holds only
// directories and regular files and a names database. It moves src next to the entries
// (<dir of entry>/.stage-<random>), makes it read-only there, top directory included, and then
// renames it to entry, so an entry is not visible writable (but see renameLuaEntry for macOS). An
// entry published meanwhile by another warm-up wins; the stage is then removed.
func (c *LuaCache) publish(src, entry string) (err error) {
	if err := checkLuaCacheTree(src); err != nil {
		return err
	}
	if !luaEntryReady(src) {
		return errors.New("the warm-up wrote no luaotfload names database")
	}
	stage := filepath.Join(filepath.Dir(entry), luaStagePrefix+rand.Text())
	if err := fsutil.Rename(src, stage); err != nil {
		return err
	}
	defer func() {
		if _, serr := os.Lstat(stage); serr == nil {
			if rerr := removeLuaTree(stage); rerr != nil && err == nil {
				slog.Warn("exporter: remove a luaotfload stage dir", "dir", stage, "err", rerr)
			}
		}
	}()
	// Check again after the move: nothing may have been swapped in between.
	if err := checkLuaCacheTree(stage); err != nil {
		return err
	}
	if err := makeTreeReadOnly(stage); err != nil {
		return err
	}
	// Only a missing entry is worth a retry: Windows refuses to rename over a directory.
	err = c.move(stage, entry, false)
	if err == nil || luaEntryReady(entry) {
		return nil
	}
	if _, lerr := os.Lstat(entry); !errors.Is(lerr, fs.ErrNotExist) {
		return err
	}
	if err := c.move(stage, entry, true); err != nil && !luaEntryReady(entry) {
		return err
	}
	return nil
}

// checkLuaCacheTree refuses a tree that holds anything but directories and regular files with
// one link.
func checkLuaCacheTree(dir string) error {
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || linkCount(info) != 1 {
			return fmt.Errorf("%s: %w: not a plain regular file in the warm-up cache", p, errReadBackRefused)
		}
		return nil
	})
}

// makeTreeReadOnly sets every file of dir to 0444 and every directory to 0555, deepest first,
// so that no later run can change the entry even without an OS sandbox.
func makeTreeReadOnly(dir string) error {
	var dirs []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		switch {
		case d.IsDir():
			dirs = append(dirs, p)
		case d.Type().IsRegular():
			return os.Chmod(p, luaEntryFilePerm)
		default:
			return fmt.Errorf("%s: %w: not a plain file", p, errReadBackRefused)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, d := range slices.Backward(dirs) {
		if err := os.Chmod(d, luaEntryDirPerm); err != nil {
			return err
		}
	}
	return nil
}

// seedLuaNames copies the names database of entry into the per-run cache of root (E15). The
// copies are writable: luaotfload may update its lookup cache in the per-run cache.
func seedLuaNames(root *os.Root, entry string) (err error) {
	for i := range luaSeedRetries {
		if err = seedLuaNamesOnce(root, entry); !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if i < luaSeedRetries-1 {
			time.Sleep(luaSeedRetryDelay)
		}
	}
	return err
}

func seedLuaNamesOnce(root *os.Root, entry string) error {
	src, err := os.OpenRoot(filepath.Join(entry, filepath.FromSlash(luaNamesDir)))
	if err != nil {
		return err
	}
	defer src.Close()
	dst := filepath.Join(texVarDirName, filepath.FromSlash(luaNamesDir))
	if err := root.MkdirAll(dst, buildDirPerm); err != nil {
		return err
	}
	ents, err := fs.ReadDir(src.FS(), ".")
	if err != nil {
		return err
	}
	for _, e := range ents {
		if !e.Type().IsRegular() {
			continue
		}
		if err := seedOne(src, root, e.Name(), filepath.Join(dst, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

func seedOne(src, root *os.Root, name, dst string) error {
	in, _, err := openReadBack(src, name, maxLuaNamesBytes)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := root.Remove(dst); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	out, err := root.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, buildFilePerm)
	if err != nil {
		return err
	}
	_, werr := io.Copy(out, in)
	if cerr := out.Close(); werr == nil {
		werr = cerr
	}
	return werr
}
