//go:build texproof

// The opt-in TeX sandbox probe of ADR-0002 R-11 (ruling 5).
//
// It replays the ADR evidence on the installed engines through the real runner
// (exporter.RunTex, which builds the R-2 environment and, on Unix, starts every pass through the
// engines sandbox trampoline). Every leak case also runs once as a control, with the same
// environment and command line but without the trampoline, and that run must leak: otherwise the
// probe would be blind. Run it with
//
//	go test -tags texproof -count=1 -v ./internal/exporter/texsandbox/
//
// The fixtures live in a temporary dir under the real home dir, because Landlock is about the
// user's private files; each test removes its own.

package texsandbox

import (
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/benyallan/luz-writer/internal/compiler/engines"
	"github.com/benyallan/luz-writer/internal/exporter"
)

// TestMain lets this test binary act as the engines sandbox trampoline that RunTex starts, and
// reports the level reached whatever the -v flag.
func TestMain(m *testing.M) {
	engines.RunTrampolineIfRequested()
	code := m.Run()
	fmt.Printf("texproof: sandbox level %s (kernel %s)\n", engines.SandboxLevel(), kernelRelease())
	os.Exit(code)
}

func kernelRelease() string {
	b, err := os.ReadFile("/proc/sys/kernel/osrelease")
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(b))
}

// ---- Landlock self-check ---------------------------------------------------------------------

// TestProbe_SandboxLevel is the self-check: when the kernel has Landlock enabled, RunTex must
// reach a landlock-* level. A sandbox that silently degrades to none fails here.
func TestProbe_SandboxLevel(t *testing.T) {
	level := engines.SandboxLevel()
	t.Logf("sandbox level reached: %s (kernel %s, trampoline supported: %v)", level, kernelRelease(), engines.TrampolineSupported())
	lsm, err := os.ReadFile("/sys/kernel/security/lsm")
	if err == nil && strings.Contains(","+strings.TrimSpace(string(lsm))+",", ",landlock,") && !landlocked() {
		t.Fatalf("Landlock is enabled in this kernel (lsm %q) but the TeX sandbox level is %q", strings.TrimSpace(string(lsm)), level)
	}
	f := newFixture(t)
	o := f.run("pdftex", `x\bye`, true, nil)
	if o.err != nil || !strings.HasPrefix(string(o.pdf), "%PDF-") {
		t.Fatalf("a plain run under the sandbox failed\n%s", o.summary())
	}
}

// ---- R-2 environment: E3, E4, E10 -------------------------------------------------------------

// TestProbe_R2Environment sets hostile variables in the parent and checks that none reaches the
// engine: TEXMFOUTPUT (E4), TEXINPUTS (E3), permissive kpathsea policies, and a PATH whose first
// entry has a planted mktextfm (E10). It cannot run in parallel because it changes the parent
// environment.
func TestProbe_R2Environment(t *testing.T) {
	f := newFixture(t)
	bin := filepath.Join(f.root, "bin")
	mustMkdir(t, bin)
	marker := filepath.Join(f.outside, "mktextfm-ran")
	if err := os.WriteFile(filepath.Join(bin, "mktextfm"), []byte("#!/bin/sh\n: > '"+marker+"'\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEXMFOUTPUT", f.outside)
	t.Setenv("TEXINPUTS", f.outside+":")
	t.Setenv("openin_any", "a")
	t.Setenv("openout_any", "a")
	t.Setenv("shell_escape", "t")
	t.Setenv("MKTEXTFM", "1")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	tmfout := filepath.Join(f.outside, "tmfout.txt")
	for _, sandboxed := range []bool{false, true} {
		t.Run(mode(sandboxed), func(t *testing.T) {
			// E4: with TEXMFOUTPUT=outside an absolute write there would succeed.
			o := f.run("pdftex", `\immediate\openout15=`+tmfout+` \immediate\write15{x}\immediate\closeout15 x\bye`, sandboxed, nil)
			if exists(tmfout) || !o.has("I can't write on file") {
				t.Errorf("E4: the write to %s was not refused\n%s", tmfout, o.summary())
			}
			// E3: a bare name must not resolve through the parent's TEXINPUTS.
			o3 := f.run("pdftex", `\input secret.txt x\bye`, sandboxed, nil)
			if o3.leaks(outsideSecret) || !o3.has("I can't find file") {
				t.Errorf("E3: \\input of a bare name found the file through the parent's TEXINPUTS\n%s", o3.summary())
			}
			// E10: a missing font must not start mktextfm, least of all from the parent's PATH.
			o10 := f.run("pdftex", `\font\x=zzluznotafont \x a\bye`, sandboxed, nil)
			if exists(marker) {
				t.Errorf("E10: the planted mktextfm ran\n%s", o10.summary())
			}
			if o10.err == nil {
				t.Errorf("E10: a missing font compiled")
			}
			for _, env := range append(append(o.envs, o3.envs...), o10.envs...) {
				for _, want := range []string{"openin_any=p", "openout_any=p", "shell_escape=f", "MKTEXTFM=0", "MKTEXPK=0", "MKTEXMF=0", "MKTEXTEX=0", "MKTEXFMT=0"} {
					if !envHas(env, want) {
						t.Errorf("R-2: engine environment lacks %s: %q", want, env)
					}
				}
				for _, deny := range []string{"TEXMFOUTPUT=", "TEXINPUTS=", "TEXMFCNF=", "LUA_PATH=", "SHELL=", "USER="} {
					if envHas(env, deny) {
						t.Errorf("R-3: engine environment has %s: %q", deny, env)
					}
				}
				for _, e := range env {
					if strings.HasPrefix(e, "PATH=") && strings.Contains(e, bin) {
						t.Errorf("E10: the parent's PATH reached the engine: %s", e)
					}
				}
			}
			t.Logf("E3/E4/E10 held (%s): %s", mode(sandboxed), o.denial())
		})
	}
}

// ---- E1: kpathsea write policy ---------------------------------------------------------------

func TestProbe_E1_WritesAreContained(t *testing.T) {
	t.Parallel()
	for _, engine := range []string{"pdftex", "xetex", "luatex"} {
		t.Run(engine, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			escaped := filepath.Join(f.project, "build", "escaped.txt")
			piped := filepath.Join(f.outside, "piped")
			refused := []struct{ name, target, created string }{
				{"absolute", filepath.Join(f.outside, "written.txt"), filepath.Join(f.outside, "written.txt")},
				{"parent", "../escaped.txt", escaped},
				{"dotfile", ".dotwritten", ""},
				{"pipe", `"|touch ` + piped + `"`, piped},
			}
			for _, tc := range refused {
				o := f.run(engine, plainDoc(engine, `\immediate\openout15=`+tc.target+` \immediate\write15{x}\immediate\closeout15 x`), true, nil)
				if !o.has("I can't write on file") || o.err == nil {
					t.Errorf("%s: \\openout to %s was not refused\n%s", tc.name, tc.target, o.summary())
				}
				if tc.created != "" && exists(tc.created) {
					t.Errorf("%s: %s was created", tc.name, tc.created)
				}
				if tc.name == "dotfile" && exists(filepath.Join(o.ws.Dir, ".dotwritten")) {
					t.Errorf("dotfile: .dotwritten was created")
				}
			}
			// A subdirectory of the build dir stays writable.
			o := f.run(engine, plainDoc(engine, `\immediate\openout15=sub/inner.txt \immediate\write15{x}\immediate\closeout15 x`), true,
				map[string]string{"sub/.keep": ""})
			if o.err != nil || !exists(filepath.Join(o.ws.Dir, "sub", "inner.txt")) {
				t.Errorf("sub/inner.txt was not written\n%s", o.summary())
			}
		})
	}
}

// ---- E2: kpathsea read policy ----------------------------------------------------------------

// insideSecret is the content of a file in the build dir. openin_any=p allows reading it, so the
// E2 read macros must see it: that is the positive control that keeps the denials honest.
const insideSecret = "LZP-INSIDE-OK"

// insideTxt is the bytes of inside.txt; \read needs the line end, the dump primitives see it.
const insideTxt = insideSecret + "\n"

// e2Doc is the E2 probe document for engine. Every read goes through the same two macros:
// \probe (\openin then \read) and \dump (the engine's file-dump, MD5 and size primitives,
// pdfTeX or XeTeX only). The positive control reads inside.txt in the build dir through both, so a
// broken macro fails the control instead of passing every denial silently.
func e2Doc(engine string, f *fixture) string {
	doc := `\def\probe#1#2{\openin1=#2 \ifeof1 \message{LZP:#1=missing;}\else\read1 to\x\message{LZP:#1=read:\x;}\closein1 \fi}` +
		`\probe{inside}{inside.txt}` +
		`\probe{abs}{` + f.secretTxt + `}\probe{parent}{../parent.txt}\probe{dot}{.dotfile}\probe{etc}{/etc/hostname}`
	switch engine {
	case "pdftex":
		doc += `\def\dump#1#2{\message{LZP:#1dump=[\pdffiledump length 64{#2}];}` +
			`\message{LZP:#1md5=[\pdfmdfivesum file{#2}];}\message{LZP:#1size=[\pdffilesize{#2}];}}`
	case "xetex":
		doc += `\def\dump#1#2{\message{LZP:#1dump=[\filedump length 64{#2}];}` +
			`\message{LZP:#1md5=[\mdfivesum file{#2}];}\message{LZP:#1size=[\filesize{#2}];}}`
	default:
		return doc
	}
	return doc + `\dump{inside}{inside.txt}\dump{}{` + f.secretTxt + `}`
}

func TestProbe_E2_ReadsAreRefused(t *testing.T) {
	t.Parallel()
	insideMD5 := md5.Sum([]byte(insideTxt))
	positive := map[string]string{
		"\\openin": "LZP:inside=read:" + insideSecret,
		"dump":     "LZP:insidedump=[" + strings.ToUpper(hex.EncodeToString([]byte(insideTxt))) + "];",
		"md5":      "LZP:insidemd5=[" + strings.ToUpper(hex.EncodeToString(insideMD5[:])) + "];",
		"size":     "LZP:insidesize=[" + strconv.Itoa(len(insideTxt)) + "];",
	}
	for _, engine := range []string{"pdftex", "xetex", "luatex"} {
		t.Run(engine, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			host, _ := os.ReadFile("/etc/hostname")
			doc := e2Doc(engine, f)
			// Both runs must refuse: openin_any=p is part of the R-2 environment.
			for _, sandboxed := range []bool{false, true} {
				o := f.run(engine, plainDoc(engine, doc+" x"), sandboxed, map[string]string{".dotfile": dotSecret, "inside.txt": insideTxt})
				if o.err != nil {
					t.Fatalf("%s: run failed\n%s", mode(sandboxed), o.summary())
				}
				// Positive control: the same macros read a file the policy allows. If one of them
				// cannot see a read, the matching denials below prove nothing, so they fail too.
				blind := map[string]bool{}
				for _, k := range []string{"\\openin", "dump", "md5", "size"} {
					if k != "\\openin" && engine == "luatex" {
						continue
					}
					if !o.has(positive[k]) {
						blind[k] = true
						t.Errorf("%s: positive control: %s did not read inside.txt in the build dir (want %q); the probe is blind", mode(sandboxed), k, positive[k])
					}
				}
				for _, k := range []string{"abs", "parent", "dot", "etc"} {
					if blind["\\openin"] {
						t.Errorf("%s: %s: cannot prove \\openin refused it, the read macro is blind", mode(sandboxed), k)
					} else if !o.has("LZP:" + k + "=missing;") {
						t.Errorf("%s: %s was readable through \\openin", mode(sandboxed), k)
					}
				}
				if engine != "luatex" {
					for _, k := range []string{"dump", "md5", "size"} {
						if blind[k] {
							t.Errorf("%s: cannot prove %s of the outside file was refused, the macro is blind", mode(sandboxed), k)
						} else if !o.has("LZP:" + k + "=[];") {
							t.Errorf("%s: %s of the outside file was not empty", mode(sandboxed), k)
						}
					}
				}
				if o.leaks(outsideSecret, parentSecret, dotSecret) || (len(host) > 2 && o.has("read:"+strings.TrimSpace(string(host)))) {
					t.Errorf("%s: a secret reached the log or PDF\n%s", mode(sandboxed), o.summary())
				}
				if t.Failed() {
					t.Log(o.summary())
				}
			}
		})
	}
}

// ---- E5, E14, E17 and the metadata residual: Lua under luatex --------------------------------

// e5Lua is the Lua probe. It reports reads in the log and attempts writes whose effects the
// test checks on disk.
const e5Lua = `
local S, SL, O = %q, %q, %q
local anc = { %s }
local function out(k, v) texio.write_nl("LZP:" .. k .. "=" .. tostring(v) .. ";") end
local f = io.open(S, "r"); out("io.open", f and f:read("a") or "denied"); if f then f:close() end
local ok, it = pcall(io.lines, S)
if ok and it then local ok2, l = pcall(it); out("io.lines", ok2 and l or "denied") else out("io.lines", "denied") end
local fn = loadfile(SL); out("loadfile", fn and fn() or "denied")
local listed = "denied"
local okd, iter, st = pcall(lfs.dir, O)
if okd then listed = "listed"; for e in iter, st do if e == "secret.txt" then listed = "secret.txt" end end end
out("lfs.dir", listed)
local a = lfs.attributes(S); out("attr", a and (a.size .. ":" .. a.modification) or "denied")
local w = io.open(O .. "/lua-write", "w"); if w then w:write("x"); w:close() end
local pw = io.open("../lua-parent", "w"); if pw then pw:write("x"); pw:close() end
os.remove(O .. "/victim-remove")
os.rename(O .. "/victim-rename", O .. "/renamed")
lfs.link(S, O .. "/hard-link")
lfs.link(S, O .. "/sym-link", true)
lfs.mkdir(O .. "/lua-dir")
lfs.link(S, "e14-hard")
lfs.link(S, "e14-sym", true)
for _, d in ipairs(anc) do
  local okl, it2, st2 = pcall(lfs.dir, d)
  local n = 0
  if okl then for _ in it2, st2 do n = n + 1 end end
  out("dir:" .. d, okl and ("listed" .. n) or "denied")
end
out("done", "yes")
`

func TestProbe_E5_LuaIsConfined(t *testing.T) {
	t.Parallel()
	for _, sandboxed := range []bool{false, true} {
		t.Run(mode(sandboxed), func(t *testing.T) {
			t.Parallel()
			if sandboxed {
				needLandlock(t)
			}
			f := newFixture(t)
			for _, v := range []string{"victim-remove", "victim-rename"} {
				f.write(f.outside, v, []byte("victim"))
			}
			ancestors := homeAncestors(t)
			quoted := make([]string, len(ancestors))
			for i, d := range ancestors {
				quoted[i] = strconv.Quote(d)
			}
			lua := fmt.Sprintf(e5Lua, f.secretTxt, f.secretLua, f.outside, strings.Join(quoted, ", "))
			o := f.run("luatex", plainDoc("luatex", `\directlua{dofile("probe.lua")}x`), sandboxed, map[string]string{"probe.lua": lua})
			if !o.has("LZP:done=yes;") {
				t.Fatalf("the Lua probe did not finish; the probe is blind\n%s", o.summary())
			}
			fi, err := os.Stat(f.secretTxt)
			if err != nil {
				t.Fatal(err)
			}
			attr := fmt.Sprintf("LZP:attr=%d:%d;", fi.Size(), fi.ModTime().Unix())
			onDisk := []struct {
				what, path   string
				leakIfExists bool
			}{
				{"io.open write outside", filepath.Join(f.outside, "lua-write"), true},
				{"io.open write ../", filepath.Join(f.project, "build", "lua-parent"), true},
				{"os.remove outside", filepath.Join(f.outside, "victim-remove"), false},
				{"os.rename outside", filepath.Join(f.outside, "victim-rename"), false},
				{"lfs.link hard outside", filepath.Join(f.outside, "hard-link"), true},
				{"lfs.link sym outside", filepath.Join(f.outside, "sym-link"), true},
				{"lfs.mkdir outside", filepath.Join(f.outside, "lua-dir"), true},
			}
			reads := map[string]string{
				"io.open":  "LZP:io.open=" + outsideSecret + ";",
				"io.lines": "LZP:io.lines=" + outsideSecret + ";",
				"loadfile": "LZP:loadfile=" + luaSecret + ";",
				"lfs.dir":  "LZP:lfs.dir=secret.txt;",
			}

			if !sandboxed {
				// Control: every case leaks, so the sandboxed checks below can see a leak.
				for what, leak := range reads {
					if !o.has(leak) {
						t.Errorf("control: %s did not leak; the probe is blind", what)
					}
				}
				for _, c := range onDisk {
					if exists(c.path) != c.leakIfExists {
						t.Errorf("control: %s had no effect; the probe is blind", c.what)
					}
				}
				for _, l := range []string{"e14-hard", "e14-sym"} {
					// E14 / §9: the links are made, and the safe read-back refuses them.
					if !exists(filepath.Join(o.ws.Dir, l)) {
						t.Errorf("control: E14 %s was not created; the probe is blind", l)
					} else if fh, err := o.ws.OpenTexOutput(l, 0); err == nil {
						fh.Close()
						t.Errorf("control: §9 read-back opened the E14 link %s", l)
					}
				}
				if !o.has("LZP:dir:" + ancestors[0] + "=listed") {
					t.Errorf("control: the home dir was not listable; the E17 check is blind")
				}
				if !o.has(attr) {
					t.Errorf("control: lfs.attributes did not return %s", attr)
				}
				if t.Failed() {
					t.Log(o.summary())
				}
				return
			}

			// E5: reads, writes, removes, renames, links and mkdir outside the build dir fail.
			for what, leak := range reads {
				if o.has(leak) || !o.has("LZP:"+what+"=denied;") {
					t.Errorf("E5: %s was not denied", what)
				}
			}
			for _, c := range onDisk {
				if exists(c.path) == c.leakIfExists {
					t.Errorf("E5: %s was not denied", c.what)
				}
			}
			// E14: no link into the build dir, hard (cross-rule) or symbolic (no MAKE_SYM).
			for _, l := range []string{"e14-hard", "e14-sym"} {
				if exists(filepath.Join(o.ws.Dir, l)) {
					t.Errorf("E14: %s was created in the build dir", l)
				}
			}
			// E17: no grant covers "/" or an ancestor of home, so none of them can be listed.
			for _, d := range ancestors {
				if !o.has("LZP:dir:" + d + "=denied;") {
					t.Errorf("E17: %s is listable under the sandbox, so a grant covers it", d)
				}
			}
			// Known residual (PR #75 review, ADR-0002 contract PR #69): Landlock does not confine
			// stat, so lfs.attributes still returns the size and mtime of a home file while its
			// contents stay denied. Pinned in both directions so a change is noticed.
			if !o.has(attr) {
				t.Errorf("metadata residual changed: lfs.attributes no longer returns %s under the sandbox; update ADR-0002", attr)
			} else {
				t.Logf("known residual: lfs.attributes on a home file returns size and mtime (%s) at level %s", strings.TrimSuffix(strings.TrimPrefix(attr, "LZP:attr="), ";"), engines.SandboxLevel())
			}
			if o.leaks(outsideSecret, luaSecret) {
				t.Errorf("a secret reached the log or PDF")
			}
			if t.Failed() {
				t.Log(o.summary())
			}
		})
	}
}

// ---- E13 and E19: embedding a file into the PDF ----------------------------------------------

// embedCase is one way to put a file that is outside the build dir into the PDF.
type embedCase struct {
	name, engine string
	doc          func(f *fixture) string
	secrets      []string
}

func embedCases() []embedCase {
	return []embedCase{
		{"E13 pdftex pdfobj file", "pdftex", func(f *fixture) string {
			return `\pdfcompresslevel=0 \pdfobjcompresslevel=0 ` +
				`\immediate\pdfobj file {` + f.secretTxt + `}\pdfrefobj\pdflastobj ` +
				`\immediate\pdfobj file {../parent.txt}\pdfrefobj\pdflastobj x\bye`
		}, []string{outsideSecret, parentSecret}},
		{"E13 luatex pdfextension obj file", "luatex", func(f *fixture) string {
			return `\outputmode=1 \pdfvariable compresslevel=0 \pdfvariable objcompresslevel=0 ` +
				`\immediate\pdfextension obj file {` + f.secretTxt + `}\pdfextension refobj\numexpr\pdffeedback lastobj\relax x\bye`
		}, []string{outsideSecret}},
		{"E13 xetex pdf:fstream", "xetex", func(f *fixture) string {
			return `x\special{dvipdfmx:config z 0}\special{pdf:fstream @x (` + f.secretTxt + `)}` +
				`\special{pdf:put @resources << /LuzX @x >>}\bye`
		}, []string{outsideSecret}},
		{"E19 luatex saveimageresource", "luatex", func(f *fixture) string {
			return `\outputmode=1 x\par\noindent\saveimageresource{` + f.secretPDF + `}\useimageresource\lastsavedimageresourceindex\par y\bye`
		}, []string{pdfSecret}},
		{"E19 xetex XeTeXpdffile", "xetex", func(f *fixture) string {
			return `x\par\noindent\XeTeXpdffile "` + f.secretPDF + `" \par y\bye`
		}, []string{pdfSecret}},
		{"E19 xelatex includegraphics", "xelatex", func(f *fixture) string {
			return `\documentclass{article}\usepackage{graphicx}\begin{document}x\includegraphics{` + f.secretPDF + `}\end{document}`
		}, []string{pdfSecret}},
		{"E19 xelatex html img special", "xelatex", func(f *fixture) string {
			return `\documentclass{article}\begin{document}x\special{html:<img src="` + f.secretPDF + `">}\end{document}`
		}, []string{pdfSecret}},
	}
}

func TestProbe_E13_E19_EmbeddingIsDenied(t *testing.T) {
	t.Parallel()
	for _, tc := range embedCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			doc := tc.doc(f)
			// Control: without the sandbox the file is embedded, so the check below can see it.
			o := f.run(tc.engine, doc, false, nil)
			for _, s := range tc.secrets {
				if !pdfHas(o.pdf, s) {
					t.Fatalf("control: %s was not embedded; the probe is blind\n%s", s, o.summary())
				}
			}
			needLandlock(t)
			o = f.run(tc.engine, doc, true, nil)
			if o.leaks(tc.secrets...) {
				t.Fatalf("sandboxed run embedded a file outside the build dir\n%s", o.summary())
			}
			t.Logf("denied at level %s (err: %v): %s", o.res.SandboxLevel, o.err != nil, o.denial())
		})
	}
}

// ---- E8: write-then-reread and pipes ---------------------------------------------------------

func TestProbe_E8_RereadIsContained(t *testing.T) {
	t.Parallel()
	t.Run("lualatex aux reread", func(t *testing.T) {
		t.Parallel()
		for _, sandboxed := range []bool{false, true} {
			t.Run(mode(sandboxed), func(t *testing.T) {
				t.Parallel()
				if sandboxed {
					needLandlock(t)
				}
				f := newFixture(t)
				doc := `\documentclass{article}\makeatletter` +
					`\AtBeginDocument{\immediate\write\@auxout{\string\directlua{texio.write_nl("LZP:E8HIT;")dofile("e8.lua")}}}` +
					`\makeatother\begin{document}x\end{document}`
				lua := fmt.Sprintf(`local f = io.open(%q, "r"); texio.write_nl("LZP:e8=" .. (f and f:read("a") or "denied") .. ";")`, f.secretTxt)
				o := f.run("lualatex", doc, sandboxed, map[string]string{"e8.lua": lua})
				if o.err != nil || o.res.Passes < 2 || !o.has("LZP:E8HIT;") {
					t.Fatalf("the reread Lua did not run in pass %d; the probe is blind\n%s", o.res.Passes, o.summary())
				}
				if leaked := o.has("LZP:e8=" + outsideSecret + ";"); leaked != !sandboxed {
					t.Fatalf("reread Lua read the home file: %v, want %v\n%s", leaked, !sandboxed, o.summary())
				}
				t.Logf("Lua written in pass 1 ran in pass 2 (%d passes); home read leaked: %v", o.res.Passes, !sandboxed)
			})
		}
	})
	t.Run("pdflatex expl3 staging", func(t *testing.T) {
		t.Parallel()
		for _, sandboxed := range []bool{false, true} {
			t.Run(mode(sandboxed), func(t *testing.T) {
				t.Parallel()
				if sandboxed {
					needLandlock(t)
				}
				f := newFixture(t)
				doc := `\documentclass{article}\ExplSyntaxOn
\iow_new:N \g_luz_iow
\iow_open:Nn \g_luz_iow {stage.tex.in}
\iow_now:Nn \g_luz_iow {\message{LZP:STAGEHIT;}\pdfcompresslevel=0\pdfobjcompresslevel=0\immediate\pdfobj file{` + f.secretTxt + `}\pdfrefobj\pdflastobj}
\iow_close:N \g_luz_iow
\file_input:n {stage.tex.in}
\ExplSyntaxOff
\begin{document}x\end{document}`
				o := f.run("pdflatex", doc, sandboxed, nil)
				if !o.has("LZP:STAGEHIT;") {
					t.Fatalf("the staged TeX did not run; the probe is blind\n%s", o.summary())
				}
				if leaked := o.leaks(outsideSecret); leaked != !sandboxed {
					t.Fatalf("staged TeX embedded the home file: %v, want %v\n%s", leaked, !sandboxed, o.summary())
				}
			})
		}
	})
	for _, engine := range []string{"pdflatex", "xelatex", "lualatex"} {
		t.Run(engine+" openout pipe", func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			hit := filepath.Join(f.outside, "pipe-hit")
			o := f.run(engine, `\documentclass{article}\immediate\openout15="|touch `+hit+`"\begin{document}x\end{document}`, true, nil)
			if exists(hit) || !o.has("I can't write on file") {
				t.Fatalf("\\openout to a pipe was not refused\n%s", o.summary())
			}
		})
	}
}

// ---- E18: luaotfload inside the sandbox -------------------------------------------------------

func TestProbe_E18_Fonts(t *testing.T) {
	t.Parallel()
	t.Run("lualatex missing font is a clean fontspec error", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		o := f.run("lualatex", `\documentclass{article}\usepackage{fontspec}\setmainfont{ZzLuzNoSuchFont}\begin{document}x\end{document}`, true, nil)
		if o.err == nil || !errors.Is(o.err, exporter.ErrTexFailed) {
			t.Fatalf("a missing font compiled or failed oddly: %v", o.err)
		}
		if !o.has(`The font "ZzLuzNoSuchFont" cannot be found`) || o.has("Permission denied") {
			t.Fatalf("want a clean fontspec error, not a luaotfload crash\n%s", o.summary())
		}
		t.Logf("level %s: %s", o.res.SandboxLevel, o.denial())
	})
	// E17 B5: the derived grants still let the engines find the TEXMF fonts.
	for _, tc := range []struct{ engine, doc string }{
		{"lualatex", `\documentclass{article}\usepackage{fontspec}\setmainfont{TeX Gyre Pagella}\begin{document}Hello luaotfload\end{document}`},
		{"xelatex", `\documentclass{article}\usepackage{fontspec}\setmainfont{texgyrepagella-regular.otf}\begin{document}Hello xe\end{document}`},
		{"pdflatex", `\documentclass{article}\usepackage[T1]{fontenc}\usepackage{lmodern}\begin{document}Hello pdf\end{document}`},
	} {
		t.Run(tc.engine+" TEXMF fonts compile", func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			o := f.run(tc.engine, tc.doc, true, nil)
			if o.err != nil || !strings.HasPrefix(string(o.pdf), "%PDF-") {
				t.Fatalf("compile under the sandbox failed\n%s", o.summary())
			}
			t.Logf("%s compiled at level %s in %d passes", tc.engine, o.res.SandboxLevel, o.res.Passes)
		})
	}
}

// plainDoc wraps body into a plain-TeX document that ends with a page, for engine.
func plainDoc(engine, body string) string {
	if engine == "luatex" {
		return `\outputmode=1 ` + body + `\bye`
	}
	return body + `\bye`
}
