package bridge

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRedactLogLine(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, in, want string }{
		{"no path", `! Undefined control sequence.`, `! Undefined control sequence.`},
		{"spaces", `(/mnt/My Drive/secret/book.tex`, `(<path>`},
		{"spaces in the file name", `(/mnt/My Drive/My Secret Book.tex)`, `(<path>)`},
		{"nested files", `(/usr/share/texmf/a.sty (/usr/share/texmf/b.cls`, `(<path> (<path>`},
		{"nested files with spaces", `(/mnt/My Drive/a b.sty (/mnt/My Drive/c.cls) (./ch.tex) [1]`, `(<path> (<path>) (./ch.tex) [1]`},
		{"text after a file", `(/usr/share/texmf/a.sty Package a 2024 loaded)`, `(<path> Package a 2024 loaded)`},
		{"text after a bare file", `reading /mnt/My Drive/a.sty again, twice`, `reading <path> again, twice`},
		{"brackets in a folder", `(/mnt/Book (final)/one [2]/a.tex (./b.tex`, `(<path> (./b.tex`},
		{"an extension in a folder", `(/mnt/old.tex files/My a.tex) done`, `(<path>) done`},
		{"several extensions", `(/mnt/a.tex b.tex c/d e.tex) done`, `(<path>) done`},
		{"dots in a folder", `(/mnt/J.R. Tolkien v1.2 x/a.tex) done`, `(<path>) done`},
		{"folder in brackets", `(/mnt/My Drive/secret) done`, `(<path>) done`},
		{"no known end", `can't write on file /mnt/My Drive/secret`, `can't write on file <path>`},
		{"line number", `/mnt/My Drive/a:12: Undefined control sequence`, `<path>:12: Undefined control sequence`},
		{"file and line number", `/mnt/My Drive/a.tex:12: Undefined /x`, `<path>:12: Undefined <path>`},
		{"end of a sentence", `Output written on /mnt/My Drive/a.pdf (3 pages).`, `Output written on <path> (3 pages).`},
		{"full stop", `I read /mnt/My Drive/a.tex. Then more.`, `I read <path>. Then more.`},
		{"double extension", `(/mnt/My Drive/a.tex.bak x/b.tex) y`, `(<path>) y`},
		{"colon in a folder", `(/mnt/Project: secret/book.tex (./b.tex`, `(<path> (./b.tex`},
		{"semicolon in a folder", `(/mnt/Notes; old; secret/book.tex) x`, `(<path>) x`},
		{"text after a colon", `cannot open /mnt/My Drive/x: No such file`, `cannot open <path>: No such file`},
		{"extension and brackets in a folder", `(/mnt/old.tex (secret)/file.tex) x`, `(<path>) x`},
		{"words after brackets in a folder", `(C:\Users\Ana\Notas; livro (final) secret\book.tex (./a.tex`, `(<path> (./a.tex`},
		{"extension, brackets and words", `(/mnt/old.tex (b) secret/book.tex) x`, `(<path>) x`},
		{"path after a semicolon", `/mnt/x; see /mnt/y.tex now`, `<path>; see <path> now`},
		{"network paths", `(\\srv\My a.tex) \\srv\b.tex c`, `(<path>) <path> c`},
		{"folder named like a file", `(/mnt/a.tex/secret (b)) x`, `(<path>) x`},
		{"accent after an extension", `(/mnt/a.texé/secret (b)) x`, `(<path>) x`},
		{"quote after a semicolon", `/mnt/My x; "a/b" c`, `<path>; "a/b" c`},
		{"quote after two semicolons", `/mnt/My x; y; "a/b" c`, `<path>; y; "a/b" c`},
		{"windows path after a semicolon", `D:\My x; see c:/z (w)`, `<path>; see <path>`},
		{"files side by side", `(/mnt/a.tex (./c.tex)(./d.tex)) x`, `(<path> (./c.tex)(./d.tex)) x`},
		{"closing bracket in a folder", `(/mnt/x) secret/book.tex) y`, `(<path>) y`},
		{"tex quotes", "File `/mnt/Bob's Drive/a b' not found.", "File `<path>' not found."},
		{"double quotes", `("/mnt/My Drive/x (final)/a b" (./c.tex`, `("<path>" (./c.tex`},
		{"unclosed quote", `("/mnt/My Drive/a.tex`, `("<path>`},
		{"fonts", `{/usr/share/texmf/pdftex.map}</usr/share/fonts/cmr10.pfb></usr/share/fonts/My Font.pfb>`, `{<path>}<<path>><<path>>`},
		{"windows", `(C:\Users\Ana Maria\book.tex (c:/texlive/a.sty) \foo`, `(<path> (<path>) \foo`},
		{"unc", `(\\server\My Share\a.tex) x`, `(<path>) x`},
		{"tex line break", `l.5 a & b \\hline c`, `l.5 a & b \\hline c`},
		{"relative paths", `(./chapters/one.tex 1/2 a/b`, `(./chapters/one.tex 1/2 a/b`},
	}
	for _, c := range cases {
		if got := redactLogLine(c.in); got != c.want {
			t.Errorf("%s:\n in   %s\n got  %s\n want %s", c.name, c.in, got, c.want)
		}
	}
}

// TeX breaks long lines in the middle of a path.
func TestRedactLog_BrokenLines(t *testing.T) {
	t.Parallel()
	pad := func(s string, n int) string { return s + strings.Repeat("x", n-len(s)) }
	for _, width := range []int{79, 80} {
		in := "first\n" + pad("(/mnt/My Drive/", width) + "\n" + pad(" secret folder/", width) + "\nsecret/a.tex) [1]\r\nlast\n"
		if got, want := redactLog(in), "first\n(<path>) [1]\nlast\n"; got != want {
			t.Errorf("width %d: %q, want %q", width, got, want)
		}
	}
	// XeTeX and LuaTeX count characters, not bytes.
	in := "(/mnt/" + strings.Repeat("é", 73) + "\nsecret/a.tex)"
	if got := redactLog(in); got != "(<path>)" {
		t.Errorf("accents: %q", got)
	}
	// LuaTeX counts bytes and breaks before a character that does not fit.
	for char, width := range map[string]int{"ç": 78, "中": 77, "😀": 76} {
		in := pad("(\"/mnt/", width) + "\n" + char + "a/secret/book.tex\")"
		if got := redactLog(in); got != `("<path>")` {
			t.Errorf("%s after %d bytes: %q", char, width, got)
		}
	}
	short := pad("(/mnt/a.tex) ", 78) + "\nnext"
	if got := redactLog(short); strings.Count(got, "\n") != 1 {
		t.Errorf("a shorter line was joined: %q", got)
	}
}

func TestRedactLog_HomeStaysReadable(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "/" {
		t.Skip("no home directory")
	}
	if got := redactLog("(" + filepath.Join(home, "a.tex") + ")"); got != "(~"+string(filepath.Separator)+"a.tex)" {
		t.Errorf("got %q", got)
	}
}

func TestRedactLogLine_LinearTime(t *testing.T) {
	t.Parallel()
	for _, unit := range []string{"(/a ", "/a b ", "`/a ", "/a.tex b/", `"/a`, "[/x)", "/a.tex.b ", "(/a.tex ", "x.tex ", "x: y/", "x (b)/", "a; b", ";/a: (", ".tex.tex.tex \\\\h\\a", ":/a.tex", "'/a.tex", "/a<.tex", "é/.tex"} {
		line := "/q" + strings.Repeat(unit, 20_000) + "y/"
		// The best of three: a busy machine can slow one run, not a linear time all of them.
		best := time.Duration(math.MaxInt64)
		for range 3 {
			start := time.Now()
			redactLogLine(line)
			if best = min(best, time.Since(start)); best <= 5*time.Second {
				break
			}
		}
		if best > 5*time.Second {
			t.Errorf("%q x 20000 took %v", unit, best)
		}
	}
}
