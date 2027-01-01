package main

import (
	"bytes"
	"embed"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// headerNotice is the license of a copyright holder whom only the header of
// a source file names. file is in texts/; it is empty when a license file of
// the module covers the holder without the name.
type headerNotice struct{ holder, license, file string }

// headerNoticesByHand are the holders that a person has looked up. The tool
// refuses any other. The texts come from the header itself or, where the
// header holds none, from the repository of the original work.
var headerNoticesByHand = []headerNotice{
	{"Allen Dang", "BSD-3-Clause", "gform.txt"},                    // github.com/AllenDang/gform, in winc
	{"Ato Araki", "BSD-3-Clause", "clipboard.txt"},                 // github.com/atotto/clipboard, in Wails
	{"Erik Dubbelboer", "MIT", "ringqueue.txt"},                    // the header, in Wails
	{"Github Inc.", "MIT", "electron.txt"},                         // github.com/electron/electron, in Wails
	{"Google Inc", "", ""},                                         // the header points to the Apache-2.0, which is the LICENSE of pprof
	{"Lucent Technologies Inc.", "MIT", "inferno.txt"},             // the header, in runtime
	{"Stephen L. Moshier", "LicenseRef-Cephes", "cephes.txt"},      // the header, in math
	{"Sun Microsystems, Inc.", "SunPro", "sun.txt"},                // the header, in math
	{"Tad Vizbaras", "", ""},                                       // the only author in the AUTHORS of winc, whose LICENSE names "winc Authors"
	{"The Go Authors", "BSD-3-Clause", "go.txt"},                   // GOROOT/LICENSE, in lo and mimetype
	{"The Oklog Authors", "", ""},                                  // the header points to the LICENSE of ulid, which is the bare Apache-2.0
	{"The W32 Authors", "BSD-3-Clause", "w32.txt"},                 // github.com/AllenDang/w32, in winc
	{"The fiat-crypto Authors", "BSD-1-Clause", "fiat-crypto.txt"}, // the header, in crypto
	{"Unicode, Inc.", "Unicode-3.0", "unicode.txt"},                // www.unicode.org/license.txt, in uniseg
	{"Vita Nuova Holdings Limited", "MIT", "inferno.txt"},          // the header, in runtime
	{"Yasuhiro Matsumoto", "MIT", "go-ole.txt"},                    // the header, in go-webview2
}

//go:embed texts
var textFiles embed.FS

func (n headerNotice) text() string {
	b, err := textFiles.ReadFile("texts/" + n.file)
	if err != nil {
		panic(err) // a name in the table above is wrong; a test reads all
	}
	return normalize(string(b))
}

// headerNotices returns the notices, by holder, of those whom a file of m
// names and none of texts, the license files of m, does.
func (m goModule) headerNotices(texts []string) ([]headerNotice, error) {
	named := fold(strings.Join(texts, "\n"))
	found := map[string]headerNotice{}
	files := slices.Clone(m.files)
	slices.Sort(files)
	for _, f := range slices.Compact(files) {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		if bytes.IndexByte(b, 0) >= 0 {
			// The WebView2 setup program in Wails: go list names it, but
			// the linker leaves it out without the tag wv2runtime.embed.
			continue
		}
		for _, h := range holders(string(b)) {
			if h != "" && strings.Contains(named, fold(h)) {
				continue
			}
			i := slices.IndexFunc(headerNoticesByHand, func(n headerNotice) bool { return fold(n.holder) == fold(h) })
			if i < 0 {
				rel, _ := filepath.Rel(m.dir, f)
				return nil, fmt.Errorf("%s: %s names the copyright holder %q, and no license file does: look up the license and add it to headerNoticesByHand", m.path, filepath.ToSlash(rel), h)
			}
			found[h] = headerNoticesByHand[i]
		}
	}
	var notices []headerNotice
	for _, h := range sortedKeys(found) {
		if found[h].file != "" {
			notices = append(notices, found[h])
		}
	}
	return notices, nil
}

var (
	// copyrightLine matches a line that claims a copyright: the word or a
	// sign before a year, or the word or © before a name. It does not match
	// the words of a license ("the above copyright notice", "COPYRIGHT
	// HOLDERS") or an item (c) of a list.
	copyrightLine = regexp.MustCompile(`(?:(?i:copyright|\(c\)|©)[\s:,]*(?:19|20)\d\d\b|(?:[Cc]opyright|(?i:copyright)\s*\([cC]\)|©)[\s:]*[A-Z]).*$`)
	copyrightSign = regexp.MustCompile(`^(?:(?i:copyright|\(c\)|©)[\s:,]*)+`)
	years         = regexp.MustCompile(`^(?:(?:19|20)\d\d|present|[\s,–-])+`)
	holderEnd     = regexp.MustCompile(`(?i)[\s.,]*(?:(?:all rights reserved|[<(]|\*/).*)?$`)
)

// holders returns the copyright holders that the lines of text name. One is
// empty when its line gives a year only.
func holders(text string) []string {
	var hs []string
	for line := range strings.Lines(text) {
		if !maybeNotice(line) {
			continue // the expressions below are slow
		}
		line = strings.TrimSpace(line)
		if strings.Contains(line, "unicode.org/license") {
			hs = append(hs, "Unicode, Inc.")
		}
		if h := copyrightLine.FindString(line); h != "" {
			h = years.ReplaceAllString(copyrightSign.ReplaceAllString(h, ""), "")
			h = strings.TrimPrefix(strings.TrimSpace(h), "by ")
			hs = append(hs, strings.TrimSpace(holderEnd.ReplaceAllString(h, "")))
		}
	}
	return hs
}

func maybeNotice(line string) bool {
	for _, s := range []string{"opyright", "OPYRIGHT", "(c)", "(C)", "©", "unicode.org/license"} {
		if strings.Contains(line, s) {
			return true
		}
	}
	return false
}

// fold makes names comparable: case, spaces, a first "The" and a last period
// do not count.
func fold(s string) string {
	s = strings.ToLower(spaces.ReplaceAllString(s, " "))
	return strings.TrimPrefix(strings.TrimSuffix(s, "."), "the ")
}
