package main

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestHolders(t *testing.T) {
	t.Parallel()
	for line, want := range map[string][]string{
		"// Copyright 2009 The Go Authors. All rights reserved.":                              {"The Go Authors"},
		" * Copyright (C) 2010-2013 Allen Dang. All Rights Reserved.":                         {"Allen Dang"},
		" * Based on x/clipboard. Copyright (c) 2013 Ato Araki. All rights reserved.":         {"Ato Araki"},
		"Copyright © 2013-2017 Yasuhiro Matsumoto, <mattn.jp@gmail.com>":                      {"Yasuhiro Matsumoto"},
		"// Heavily inspired by Electron (c) 2013-2020 Github Inc.":                           {"Github Inc"},
		"// Copyright 1984, 1987, 1989, 1992, 2000 by Stephen L. Moshier":                     {"Stephen L. Moshier"},
		"// Revisions Copyright © 2000-2007 Vita Nuova Holdings Limited (www.vitanuova.com).": {"Vita Nuova Holdings Limited"},
		"/* Copyright 2019-present, Evan You */":                                              {"Evan You"},
		"// Copyright (c) Microsoft Corporation.":                                             {"Microsoft Corporation"},
		"# Copyright The X Authors":                                                           {"The X Authors"},
		"COPYRIGHT 2020 ACME":                                                                 {"ACME"},
		"// COPYRIGHT (C) ACME":                                                               {"ACME"},
		"// © Jane Doe":                                                                       {"Jane Doe"},
		"// (c) 2020":                                                                         {""},
		"// on 5 May. See https://www.unicode.org/license.html for the Unicode":               {"Unicode, Inc."},

		"The above copyright notice and this permission notice shall be included": nil,
		"AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM":                    nil,
		"// (c) Failing all the above, memory is mapped.":                         nil,
		"if isSpace(c) { // 2009":                                                 nil,
		"{0x00A9, 0x00A9, prN}, // So  COPYRIGHT SIGN":                            nil,
		"0xA9: pS | pp, // '©'":                                                   nil,
	} {
		if got := holders("first\n" + line + "\r\nlast"); !reflect.DeepEqual(got, want) {
			t.Errorf("holders(%q) = %q, want %q", line, got, want)
		}
	}
}

// TestGoModule_HeaderNotices: a holder that only a file header names needs a
// text, and one that nobody has looked up is refused.
func TestGoModule_HeaderNotices(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	write(t, dir, map[string]string{
		"LICENSE":  "Copyright 2020 Some\n Owner.\n" + mit,
		"a.go":     "// Copyright (c) 2021 The some Owner. All rights reserved.",
		"b.go":     "// Copyright 2013 Ato Araki",
		"c.go":     "// Copyright 2015 Erik Dubbelboer",
		"bad.go":   "// Copyright 2024 Nobody Known",
		"empty.go": "// Copyright 2024",
		"tool.exe": "MZ\x00\nCopyright 2024 Nobody Known",
	})
	component := func(files ...string) (component, error) {
		m := goModule{path: "example.com/m", version: "v1", dir: dir}
		for _, f := range files {
			m.files = append(m.files, filepath.Join(dir, f))
		}
		return m.component()
	}
	c, err := component("c.go", "a.go", "b.go", "b.go", "tool.exe")
	if err != nil {
		t.Fatal(err)
	}
	if c.license != "BSD-3-Clause AND MIT" || len(c.texts) != 3 ||
		!strings.Contains(c.texts[1], "Ato Araki") || !strings.Contains(c.texts[2], "Erik Dubbelboer") {
		t.Errorf("license %q, %d texts: %.60q", c.license, len(c.texts), c.texts)
	}
	for _, f := range []string{"bad.go", "empty.go"} {
		if _, err := component("a.go", f); err == nil || !strings.Contains(err.Error(), "example.com/m: "+f) {
			t.Errorf("%s: error %v, want one that names the file", f, err)
		}
	}
}

// TestHeaderNotices_AreInUse: every entry made by hand has a text, and
// stands for a holder whom a linked file names.
func TestHeaderNotices_AreInUse(t *testing.T) {
	t.Parallel()
	mods, err := goModules(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	inHeaders := map[string]bool{}
	for _, m := range mods {
		slices.Sort(m.files)
		for _, f := range slices.Compact(m.files) {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			for _, h := range holders(string(b)) {
				inHeaders[fold(h)] = true
			}
		}
	}
	for _, n := range headerNoticesByHand {
		if n.file != "" && len(n.text()) < 100 {
			t.Errorf("%s: no text in %s", n.holder, n.file)
		}
		if !inHeaders[fold(n.holder)] {
			t.Errorf("%s: no linked file names this holder: remove the entry", n.holder)
		}
	}
}
