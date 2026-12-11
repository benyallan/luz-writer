package exporter

import (
	"context"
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
	"slices"
	"strings"
	"sync"

	"github.com/benyallan/luz-writer/internal/compiler/engines"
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

const (
	// luaCacheAppDir and luaCacheVarDir name the default root under os.UserCacheDir (ADR-0002
	// §6). The engines package grants this same path under home (appCacheExemptDir).
	luaCacheAppDir = "luz-writer"
	luaCacheVarDir = "texmf-var"
	// luaCacheKeyVersion changes every key when the entry layout or the warm-up changes.
	luaCacheKeyVersion = "lw162-v1"
	// luaWarmupProfile is the profile id of warm-up workspaces.
	luaWarmupProfile = "warmup"
	// luaCacheDirPerm is the mode of the cache root.
	luaCacheDirPerm fs.FileMode = 0o700
	// luaEntryDirPerm and luaEntryFilePerm make a published entry read-only.
	luaEntryDirPerm  fs.FileMode = 0o555
	luaEntryFilePerm fs.FileMode = 0o444
	// maxLuaFontBytes bounds one imported font file of a font set.
	maxLuaFontBytes = 256 << 20
	// maxLuaNamesBytes bounds one file of the names database the runner seeds.
	maxLuaNamesBytes = 256 << 20
)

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
// processes: warm-ups of one font set are serialized in a process, and a warm-up publishes its
// entry with a rename that never replaces an existing entry.
type LuaCache struct {
	// Root is the resolved, absolute cache root.
	Root string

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

// NewLuaCache creates root (mode 0700) when missing and returns the cache there. root must be
// an absolute path.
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
	if info, err := os.Stat(r); err != nil || !info.IsDir() {
		return nil, fmt.Errorf("exporter: lua cache: root %s is not a directory", r)
	}
	return &LuaCache{Root: r}, nil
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

// luaCacheKey identifies the entry of set for the engine at binary: the engine's real path,
// size and modification time (a TeX update changes the key), the sorted font names, and the
// sorted imported font files with the SHA-256 of their content, read from wsRoot.
func luaCacheKey(binary string, wsRoot *os.Root, set LuaFontSet) (string, error) {
	real, err := filepath.EvalSymlinks(binary)
	if err != nil {
		return "", err
	}
	st, err := os.Stat(real)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%d\x00%d\x00", luaCacheKeyVersion, real, st.Size(), st.ModTime().UnixNano())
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
	key, err := luaCacheKey(binary, wsRoot, opts.FontSet)
	if err != nil {
		return "", false, fmt.Errorf("exporter: lua cache key: %w", err)
	}
	entry = filepath.Join(c.Root, key)
	mu := c.lock(key)
	mu.Lock()
	defer mu.Unlock()
	if luaEntryReady(entry) {
		return entry, true, nil
	}
	if err := c.warmUp(ctx, r, binary, wsRoot, entry, opts); err != nil {
		if ctx.Err() != nil {
			return "", false, fmt.Errorf("exporter: lua cache warm-up cancelled: %w", context.Cause(ctx))
		}
		slog.Warn("exporter: luaotfload warm-up failed; running with a cold per-run cache", "entry", entry, "err", err)
		return "", false, nil
	}
	return entry, luaEntryReady(entry), nil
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
// skipped, so the warm-up still caches the rest, and the normal run reports the missing font as
// a clean fontspec error (E18).
func luaWarmupTeX(set LuaFontSet) string {
	var b strings.Builder
	b.WriteString("\\documentclass{article}\n\\usepackage{fontspec}\n")
	b.WriteString("\\newcommand\\luzshapes{x\\textbf{x}\\textit{x}\\textbf{\\textit{x}}\\par}\n")
	b.WriteString("\\begin{document}\n\\luzshapes\n")
	names := slices.Clone(set.Names)
	slices.Sort(names)
	for _, n := range slices.Compact(names) {
		fmt.Fprintf(&b, "\\IfFontExistsTF{%s}{{\\fontspec{%s}\\luzshapes}}{}\n", n, n)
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
	// The same limits as the run; the document is the app's, so no trust question is asked.
	warm := opts
	warm.LuaCache = nil
	warm.FontSet = LuaFontSet{}
	warm.HasCustomTeX = false
	warm.TrustConfirmed = nil
	if _, err := RunTex(ctx, r, binary, ws, "main.tex", warm); err != nil {
		return err
	}
	return publishLuaEntry(filepath.Join(ws.Dir, texVarDirName), entry)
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
	return ws.WriteFile(filepath.FromSlash(name), data)
}

// publishLuaEntry renames the warm-up cache src to entry, after checking that src holds only
// directories and regular files and a names database, and then makes entry read-only. An entry
// published meanwhile by another warm-up wins; src is then left to the workspace cleanup.
func publishLuaEntry(src, entry string) error {
	if err := checkLuaCacheTree(src); err != nil {
		return err
	}
	if !luaEntryReady(src) {
		return errors.New("the warm-up wrote no luaotfload names database")
	}
	if err := os.Rename(src, entry); err != nil {
		if luaEntryReady(entry) {
			return nil
		}
		return err
	}
	return makeTreeReadOnly(entry)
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
func seedLuaNames(root *os.Root, entry string) error {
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
