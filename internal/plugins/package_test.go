package plugins_test

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"hash/crc32"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/benyallan/luz-writer/internal/platform/fsutil"
	"github.com/benyallan/luz-writer/internal/plugins"
)

// Test keys are derived from fixed seeds so that every run signs the same
// bytes. They are test-only keys and never trusted outside these tests.
var (
	testKey  = ed25519.NewKeyFromSeed(bytes.Repeat([]byte{0x11}, ed25519.SeedSize))
	otherKey = ed25519.NewKeyFromSeed(bytes.Repeat([]byte{0x22}, ed25519.SeedSize))
)

// digestKAT is the PackageDigest of TestPackageDigest_SignedBytesFormat.
const digestKAT = "e556d5505aa6c8ca5dfcd53266c607a73f15343445ca600bfd9f5e6db9e7e26e"

type nopCloser struct{ io.Writer }

func (nopCloser) Close() error { return nil }

type mapTrust map[string]ed25519.PublicKey

func (m mapTrust) PublicKey(fp string) (ed25519.PublicKey, bool) {
	k, ok := m[fp]
	return k, ok
}

func pub(k ed25519.PrivateKey) ed25519.PublicKey { return k.Public().(ed25519.PublicKey) }

func trustTestKey() mapTrust {
	return mapTrust{plugins.KeyFingerprint(pub(testKey)): pub(testKey)}
}

// manifestFor returns a valid plugin.json whose publisher fingerprint is the
// one of key, with entrypoints replaced by entry when non-empty.
func manifestFor(t *testing.T, key ed25519.PrivateKey, entry string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "manifests", "default-grace.json"))
	if err != nil {
		t.Fatal(err)
	}
	s := strings.Replace(string(b), "sha256:"+strings.Repeat("0", 64), plugins.KeyFingerprint(pub(key)), 1)
	if entry != "" {
		s = strings.Replace(s, `"entrypoints": {}`, `"entrypoints": `+entry, 1)
	}
	return []byte(s)
}

// entry is one archive entry. A nil sig field in pkgSpec means "sign files
// with testKey".
type entry struct {
	name   string
	data   []byte
	mode   fs.FileMode // 0 = regular file without Unix mode bits
	method uint16
}

func validFiles(t *testing.T) map[string][]byte {
	return map[string][]byte{
		plugins.ManifestFile: manifestFor(t, testKey, ""),
		"assets/logo.svg":    []byte("<svg/>"),
		"assets/b/deep.txt":  []byte("deep"),
		"README.md":          []byte("# readme\n"),
	}
}

func sign(key ed25519.PrivateKey, files map[string][]byte) []byte {
	d := plugins.PackageDigest(files)
	return ed25519.Sign(key, d[:])
}

// entriesOf returns files (sorted, plugin.json first) plus signature.sig.
func entriesOf(files map[string][]byte, sig []byte) []entry {
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	slices.Sort(names)
	es := make([]entry, 0, len(names)+1)
	for _, n := range names {
		es = append(es, entry{name: n, data: files[n], method: zip.Deflate})
	}
	if sig != nil {
		es = append(es, entry{name: plugins.SignatureFile, data: sig, method: zip.Store})
	}
	return es
}

func buildZip(t *testing.T, es []entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, e := range es {
		h := &zip.FileHeader{Name: e.name, Method: e.method}
		if e.mode != 0 {
			h.SetMode(e.mode)
		}
		f, err := w.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write(e.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func writePkg(t *testing.T, raw []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "org.example.minimal-0.1.0.luzplugin")
	if err := os.WriteFile(p, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func validZip(t *testing.T) []byte {
	files := validFiles(t)
	return buildZip(t, entriesOf(files, sign(testKey, files)))
}

func mustReject(t *testing.T, raw []byte, trust plugins.TrustStore) error {
	t.Helper()
	p, err := plugins.ReadPackage(writePkg(t, raw), trust)
	if err == nil {
		t.Fatalf("ReadPackage accepted the package: %v", p.Manifest.ID)
	}
	if !errors.Is(err, plugins.ErrPluginSignature) {
		t.Fatalf("error %v does not wrap ErrPluginSignature", err)
	}
	return err
}

func TestReadPackage_ValidVerifiesAndExtracts(t *testing.T) {
	t.Parallel()
	files := validFiles(t)
	raw := buildZip(t, append([]entry{{name: "assets/", mode: fs.ModeDir | 0o755}}, entriesOf(files, sign(testKey, files))...))
	p, err := plugins.ReadPackage(writePkg(t, raw), trustTestKey())
	if err != nil {
		t.Fatalf("ReadPackage: %v", err)
	}
	if p.Manifest.ID != "org.example.minimal" {
		t.Fatalf("manifest id = %q", p.Manifest.ID)
	}
	if _, ok := p.Files[plugins.SignatureFile]; ok {
		t.Fatal("signature.sig must not be part of Files")
	}
	if len(p.Files) != len(files) {
		t.Fatalf("Files has %d entries, want %d", len(p.Files), len(files))
	}

	dir := filepath.Join(t.TempDir(), "out")
	if err := p.ExtractTo(dir); err != nil {
		t.Fatalf("ExtractTo: %v", err)
	}
	for name, want := range files {
		got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s: got %q, %v", name, got, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, plugins.SignatureFile)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("signature.sig extracted: %v", err)
	}
}

func TestReadPackage_StoredEntriesWithoutDataDescriptor(t *testing.T) {
	t.Parallel()
	files := validFiles(t)
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, e := range entriesOf(files, sign(testKey, files)) {
		h := &zip.FileHeader{Name: e.name, Method: zip.Store, CRC32: crc32.ChecksumIEEE(e.data),
			CompressedSize64: uint64(len(e.data)), UncompressedSize64: uint64(len(e.data))}
		f, err := w.CreateRaw(h)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Write(e.data)
	}
	_ = w.Close()
	if _, err := plugins.ReadPackage(writePkg(t, buf.Bytes()), trustTestKey()); err != nil {
		t.Fatalf("ReadPackage: %v", err)
	}
}

// TestPackageDigest_SignedBytesFormat pins the canonical signed bytes: the
// SHA-256 of one "<path>\x00<sha256hex>\n" line for plugin.json, then one
// per other file sorted bytewise.
func TestPackageDigest_SignedBytesFormat(t *testing.T) {
	t.Parallel()
	files := map[string][]byte{
		"plugin.json": []byte("{}"),
		"b.txt":       []byte("b"),
		"B.txt":       []byte("B"),
		"a/z.txt":     []byte("z"),
		"a.txt":       []byte(""),
	}
	hexOf := func(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }
	var lines strings.Builder
	for _, n := range []string{"plugin.json", "B.txt", "a.txt", "a/z.txt", "b.txt"} {
		lines.WriteString(n + "\x00" + hexOf(files[n]) + "\n")
	}
	want := sha256.Sum256([]byte(lines.String()))
	if got := plugins.PackageDigest(files); got != want {
		t.Fatalf("PackageDigest = %x, want %x", got, want)
	}
	// Known answer: locks the format against accidental change.
	if got := hex.EncodeToString(want[:]); got != digestKAT {
		t.Fatalf("digest = %s, want known answer %s", got, digestKAT)
	}
}

func TestKeyFingerprint_IsSHA256OfRawKey(t *testing.T) {
	t.Parallel()
	sum := sha256.Sum256(pub(testKey))
	if got, want := plugins.KeyFingerprint(pub(testKey)), "sha256:"+hex.EncodeToString(sum[:]); got != want {
		t.Fatalf("KeyFingerprint = %s, want %s", got, want)
	}
}

func TestReadPackage_SignatureFailures(t *testing.T) {
	t.Parallel()
	hexOf := func(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }
	cases := map[string]func(t *testing.T) ([]byte, plugins.TrustStore){
		"tampered file": func(t *testing.T) ([]byte, plugins.TrustStore) {
			files := validFiles(t)
			sig := sign(testKey, files)
			files["README.md"] = []byte("# evil\n")
			return buildZip(t, entriesOf(files, sig)), trustTestKey()
		},
		"tampered manifest": func(t *testing.T) ([]byte, plugins.TrustStore) {
			files := validFiles(t)
			sig := sign(testKey, files)
			files[plugins.ManifestFile] = bytes.Replace(files[plugins.ManifestFile], []byte("Minimal"), []byte("Evilish"), 1)
			return buildZip(t, entriesOf(files, sig)), trustTestKey()
		},
		"added unsigned file": func(t *testing.T) ([]byte, plugins.TrustStore) {
			files := validFiles(t)
			sig := sign(testKey, files)
			files["dist/extra.js"] = []byte("evil()")
			return buildZip(t, entriesOf(files, sig)), trustTestKey()
		},
		"removed file": func(t *testing.T) ([]byte, plugins.TrustStore) {
			files := validFiles(t)
			sig := sign(testKey, files)
			delete(files, "README.md")
			return buildZip(t, entriesOf(files, sig)), trustTestKey()
		},
		"renamed file": func(t *testing.T) ([]byte, plugins.TrustStore) {
			files := validFiles(t)
			sig := sign(testKey, files)
			files["README.txt"] = files["README.md"]
			delete(files, "README.md")
			return buildZip(t, entriesOf(files, sig)), trustTestKey()
		},
		"wrong key": func(t *testing.T) ([]byte, plugins.TrustStore) {
			files := validFiles(t) // manifest names testKey's fingerprint
			return buildZip(t, entriesOf(files, sign(otherKey, files))), trustTestKey()
		},
		"unknown fingerprint": func(t *testing.T) ([]byte, plugins.TrustStore) {
			files := validFiles(t)
			return buildZip(t, entriesOf(files, sign(testKey, files))), mapTrust{}
		},
		"nil trust store": func(t *testing.T) ([]byte, plugins.TrustStore) {
			return validZip(t), nil
		},
		"trusted key does not hash to fingerprint": func(t *testing.T) ([]byte, plugins.TrustStore) {
			files := validFiles(t)
			files[plugins.ManifestFile] = manifestFor(t, testKey, "")
			fp := plugins.KeyFingerprint(pub(testKey))
			return buildZip(t, entriesOf(files, sign(otherKey, files))), mapTrust{fp: pub(otherKey)}
		},
		"malformed trusted key": func(t *testing.T) ([]byte, plugins.TrustStore) {
			return validZip(t), mapTrust{plugins.KeyFingerprint(pub(testKey)): pub(testKey)[:31]}
		},
		"unsigned": func(t *testing.T) ([]byte, plugins.TrustStore) {
			return buildZip(t, entriesOf(validFiles(t), nil)), trustTestKey()
		},
		"empty signature": func(t *testing.T) ([]byte, plugins.TrustStore) {
			return buildZip(t, entriesOf(validFiles(t), []byte{})), trustTestKey()
		},
		"hex-encoded signature": func(t *testing.T) ([]byte, plugins.TrustStore) {
			files := validFiles(t)
			return buildZip(t, entriesOf(files, []byte(hex.EncodeToString(sign(testKey, files))))), trustTestKey()
		},
		"signature over raw concatenated content": func(t *testing.T) ([]byte, plugins.TrustStore) {
			files := validFiles(t)
			var all []byte
			for _, e := range entriesOf(files, nil) {
				all = append(all, e.data...)
			}
			return buildZip(t, entriesOf(files, ed25519.Sign(testKey, all))), trustTestKey()
		},
		"signature over lines, not their digest": func(t *testing.T) ([]byte, plugins.TrustStore) {
			files := validFiles(t)
			var lines strings.Builder
			lines.WriteString("plugin.json\x00" + hexOf(files["plugin.json"]) + "\n")
			for _, n := range []string{"README.md", "assets/b/deep.txt", "assets/logo.svg"} {
				lines.WriteString(n + "\x00" + hexOf(files[n]) + "\n")
			}
			return buildZip(t, entriesOf(files, ed25519.Sign(testKey, []byte(lines.String())))), trustTestKey()
		},
		"plugin.json not first in signed lines": func(t *testing.T) ([]byte, plugins.TrustStore) {
			files := validFiles(t)
			var lines strings.Builder
			for _, n := range []string{"README.md", "assets/b/deep.txt", "assets/logo.svg", "plugin.json"} {
				lines.WriteString(n + "\x00" + hexOf(files[n]) + "\n")
			}
			d := sha256.Sum256([]byte(lines.String()))
			return buildZip(t, entriesOf(files, ed25519.Sign(testKey, d[:]))), trustTestKey()
		},
		"signature covering signature.sig itself": func(t *testing.T) ([]byte, plugins.TrustStore) {
			files := validFiles(t)
			withSig := map[string][]byte{plugins.SignatureFile: make([]byte, 64)}
			for k, v := range files {
				withSig[k] = v
			}
			return buildZip(t, entriesOf(files, sign(testKey, withSig))), trustTestKey()
		},
		"signature over manifest only": func(t *testing.T) ([]byte, plugins.TrustStore) {
			files := validFiles(t)
			d := sha256.Sum256(files[plugins.ManifestFile])
			return buildZip(t, entriesOf(files, ed25519.Sign(testKey, d[:]))), trustTestKey()
		},
		"missing manifest": func(t *testing.T) ([]byte, plugins.TrustStore) {
			files := validFiles(t)
			delete(files, plugins.ManifestFile)
			return buildZip(t, entriesOf(files, sign(testKey, files))), trustTestKey()
		},
		"invalid manifest": func(t *testing.T) ([]byte, plugins.TrustStore) {
			files := validFiles(t)
			files[plugins.ManifestFile] = []byte(`{"schemaVersion":"9"}`)
			return buildZip(t, entriesOf(files, sign(testKey, files))), trustTestKey()
		},
		"entrypoint not in package": func(t *testing.T) ([]byte, plugins.TrustStore) {
			files := validFiles(t)
			files[plugins.ManifestFile] = manifestFor(t, testKey, `{"backend": "dist/backend.js"}`)
			return buildZip(t, entriesOf(files, sign(testKey, files))), trustTestKey()
		},
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			raw, trust := build(t)
			mustReject(t, raw, trust)
		})
	}
}

func TestReadPackage_EntrypointPresentIsAccepted(t *testing.T) {
	t.Parallel()
	files := validFiles(t)
	files[plugins.ManifestFile] = manifestFor(t, testKey, `{"backend": "dist/backend.js"}`)
	files["dist/backend.js"] = []byte("export default {}")
	if _, err := plugins.ReadPackage(writePkg(t, buildZip(t, entriesOf(files, sign(testKey, files)))), trustTestKey()); err != nil {
		t.Fatalf("ReadPackage: %v", err)
	}
}

// signedWith builds a correctly signed archive that also holds extra.
func signedWith(t *testing.T, extra ...entry) []byte {
	t.Helper()
	files := validFiles(t)
	for _, e := range extra {
		if e.mode == 0 && !strings.HasSuffix(e.name, "/") {
			files[e.name] = e.data
		}
	}
	es := entriesOf(files, sign(testKey, files))
	for _, e := range extra {
		if e.mode != 0 || strings.HasSuffix(e.name, "/") {
			es = append(es, e)
		}
	}
	return buildZip(t, es)
}

func TestReadPackage_RejectsHostileEntryNames(t *testing.T) {
	t.Parallel()
	traversal := []string{
		"../evil.txt",
		"assets/../../evil.txt",
		"/etc/evil.txt",
		"..\\evil.txt",
		"assets\\..\\..\\evil.txt",
		"C:/evil.txt",
		"C:evil.txt",
		"evil.txt\x00.png",
		"./evil.txt",
		"assets//evil.txt",
		"assets/./evil.txt",
		"..",
	}
	other := []string{
		"evil.",
		"assets/CON.txt",
		"nul",
		"com1.js",
		"caf\u00e9.txt",
		"sp ace.txt",
		"new\nline.txt",
		strings.Repeat("a", 241),
	}
	for _, name := range traversal {
		t.Run("traversal "+name, func(t *testing.T) {
			t.Parallel()
			err := mustReject(t, signedWith(t, entry{name: name, data: []byte("x"), method: zip.Deflate}), trustTestKey())
			if !errors.Is(err, fsutil.ErrPathTraversal) {
				t.Fatalf("error %v does not wrap fsutil.ErrPathTraversal", err)
			}
		})
	}
	for _, name := range other {
		t.Run("name "+name, func(t *testing.T) {
			t.Parallel()
			mustReject(t, signedWith(t, entry{name: name, data: []byte("x"), method: zip.Deflate}), trustTestKey())
		})
	}
}

func TestReadPackage_RejectsNonRegularEntries(t *testing.T) {
	t.Parallel()
	cases := map[string]entry{
		"symlink to outside":          {name: "assets/link", data: []byte("../../../../etc/passwd"), mode: fs.ModeSymlink | 0o777},
		"symlink to inside":           {name: "link", data: []byte("README.md"), mode: fs.ModeSymlink | 0o777},
		"named pipe":                  {name: "fifo", mode: fs.ModeNamedPipe | 0o644},
		"device":                      {name: "dev", mode: fs.ModeDevice | 0o644},
		"dir name, file mode":         {name: "assets2/", mode: 0o644 | fs.ModeSetuid},
		"setuid regular file":         {name: "suid", data: []byte("x"), mode: fs.ModeSetuid | 0o755},
		"dir entry named like a file": {name: "README.md/", mode: fs.ModeDir | 0o755},
	}
	for name, e := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			mustReject(t, signedWith(t, e), trustTestKey())
		})
	}
}

func TestReadPackage_RejectsDuplicates(t *testing.T) {
	t.Parallel()
	files := validFiles(t)
	sig := sign(testKey, files)
	base := entriesOf(files, sig)
	cases := map[string][]entry{
		"exact duplicate":             append(slices.Clone(base), entry{name: "README.md", data: []byte("# evil\n")}),
		"duplicate signature":         append(slices.Clone(base), entry{name: plugins.SignatureFile, data: sig}),
		"case-folded duplicate":       append(slices.Clone(base), entry{name: "readme.md", data: []byte("x")}),
		"case-folded manifest":        append(slices.Clone(base), entry{name: "PLUGIN.JSON", data: files[plugins.ManifestFile]}),
		"case-folded directory":       append(slices.Clone(base), entry{name: "ASSETS/logo.svg", data: []byte("x")}),
		"file shadows directory":      append(slices.Clone(base), entry{name: "assets", data: []byte("x")}),
		"file shadows directory (ci)": append(slices.Clone(base), entry{name: "Assets/B", data: []byte("x")}),
		"dir entry shadows file":      append(slices.Clone(base), entry{name: "readme.MD/", mode: fs.ModeDir | 0o755}),
	}
	for name, es := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			mustReject(t, buildZip(t, es), trustTestKey())
		})
	}
}

// deflated returns a raw deflate stream of n zero bytes.
func deflated(t *testing.T, n int) []byte {
	t.Helper()
	var buf bytes.Buffer
	fw, _ := flate.NewWriter(&buf, flate.BestCompression)
	chunk := make([]byte, 1<<20)
	for n > 0 {
		c := min(n, len(chunk))
		_, _ = fw.Write(chunk[:c])
		n -= c
	}
	_ = fw.Close()
	return buf.Bytes()
}

func TestReadPackage_RejectsZipBombs(t *testing.T) {
	t.Parallel()
	zeros := func(n int) []byte { return make([]byte, n) }

	t.Run("entry over the per-entry limit", func(t *testing.T) {
		t.Parallel()
		mustReject(t, signedWith(t, entry{name: "big.bin", data: zeros(plugins.MaxEntrySize + 1), method: zip.Deflate}), trustTestKey())
	})
	t.Run("manifest over its own limit", func(t *testing.T) {
		t.Parallel()
		// Correctly signed: only the size is wrong.
		files := validFiles(t)
		m := files[plugins.ManifestFile]
		files[plugins.ManifestFile] = append(m, bytes.Repeat([]byte(" "), plugins.MaxManifestSize+1-len(m))...)
		err := mustReject(t, buildZip(t, entriesOf(files, sign(testKey, files))), trustTestKey())
		if !strings.Contains(err.Error(), "plugin.json has 1048577 bytes") {
			t.Fatalf("err = %v, want the size of plugin.json", err)
		}
	})
	t.Run("entries over the total limit", func(t *testing.T) {
		t.Parallel()
		n := plugins.MaxUncompressedSize/3 + 1
		mustReject(t, signedWith(t,
			entry{name: "a.bin", data: zeros(n), method: zip.Deflate},
			entry{name: "b.bin", data: zeros(n), method: zip.Deflate},
			entry{name: "c.bin", data: zeros(n), method: zip.Deflate},
		), trustTestKey())
	})
	t.Run("just under the total limit is accepted", func(t *testing.T) {
		t.Parallel()
		small := validFiles(t)
		small["a.bin"] = zeros(plugins.MaxEntrySize)
		small["b.bin"] = zeros(plugins.MaxEntrySize)
		if _, err := plugins.ReadPackage(writePkg(t, buildZip(t, entriesOf(small, sign(testKey, small)))), trustTestKey()); err != nil {
			t.Fatalf("ReadPackage: %v", err)
		}
	})
	t.Run("header understates the size", func(t *testing.T) {
		t.Parallel()
		// Claims 10 bytes; the deflate stream expands to 30 MiB. Only the
		// bytes actually read (capped at MaxEntrySize+1) decide.
		const actual = 30 << 20
		stream := deflated(t, actual)
		var buf bytes.Buffer
		w := zip.NewWriter(&buf)
		files := validFiles(t)
		for _, e := range entriesOf(files, sign(testKey, files)) {
			f, _ := w.CreateHeader(&zip.FileHeader{Name: e.name, Method: e.method})
			_, _ = f.Write(e.data)
		}
		f, err := w.CreateRaw(&zip.FileHeader{Name: "bomb.bin", Method: zip.Deflate,
			CRC32: crc32.ChecksumIEEE(make([]byte, 10)), CompressedSize64: uint64(len(stream)), UncompressedSize64: 10})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Write(stream)
		_ = w.Close()
		mustReject(t, buf.Bytes(), trustTestKey())
	})
	t.Run("header overstates the size", func(t *testing.T) {
		t.Parallel()
		data := []byte("tiny")
		var buf bytes.Buffer
		w := zip.NewWriter(&buf)
		files := validFiles(t)
		for _, e := range entriesOf(files, sign(testKey, files)) {
			f, _ := w.CreateHeader(&zip.FileHeader{Name: e.name, Method: e.method})
			_, _ = f.Write(e.data)
		}
		f, _ := w.CreateRaw(&zip.FileHeader{Name: "liar.bin", Method: zip.Store,
			CRC32: crc32.ChecksumIEEE(data), CompressedSize64: uint64(len(data)), UncompressedSize64: plugins.MaxEntrySize + 1})
		_, _ = f.Write(data)
		_ = w.Close()
		mustReject(t, buf.Bytes(), trustTestKey())
	})
	t.Run("too many entries", func(t *testing.T) {
		t.Parallel()
		n := plugins.MaxEntries - len(validFiles(t)) // with signature.sig, one too many
		extra := make([]entry, 0, n)
		for i := range n {
			extra = append(extra, entry{name: "e/" + strings.Repeat("x", 1+i%7) + "-" + hex.EncodeToString([]byte{byte(i >> 8), byte(i)}), method: zip.Store})
		}
		mustReject(t, signedWith(t, extra...), trustTestKey())
	})
	t.Run("package file over the size cap", func(t *testing.T) {
		t.Parallel()
		raw := append(validZip(t), make([]byte, plugins.MaxPackageFileSize)...)
		mustReject(t, raw, trustTestKey())
	})
}

// LW-160: archive/zip allocates for every central directory record, so a flood of them must be
// refused before it runs, also when the end record gives a small count.
func TestReadPackage_RejectsDirectoryFloodBeforeParsingIt(t *testing.T) { // not parallel: counts allocations
	const records = 200_000
	raw := make([]byte, records*46+22)
	for i := range records {
		binary.LittleEndian.PutUint32(raw[i*46:], 0x02014b50)
	}
	end := raw[records*46:]
	binary.LittleEndian.PutUint32(end, 0x06054b50)
	binary.LittleEndian.PutUint16(end[8:], records%(1<<16))
	binary.LittleEndian.PutUint16(end[10:], records%(1<<16))
	binary.LittleEndian.PutUint32(end[12:], records*46)

	withCount := func(count uint16) []byte {
		b := slices.Clone(raw)
		binary.LittleEndian.PutUint16(b[len(b)-14:], count)
		binary.LittleEndian.PutUint16(b[len(b)-12:], count)
		return b
	}
	// archive/zip looks for a zip64 end record when the size is 0xffff, and takes the count, the size
	// and the offset from it.
	le := binary.LittleEndian
	zip64 := slices.Clone(raw[:records*46])
	zip64 = le.AppendUint32(zip64, 0x06064b50)
	zip64 = le.AppendUint64(zip64, 44)
	zip64 = append(zip64, make([]byte, 12)...) // versions and disks
	zip64 = le.AppendUint64(zip64, records)
	zip64 = le.AppendUint64(zip64, records)
	zip64 = le.AppendUint64(zip64, records*46)
	zip64 = le.AppendUint64(zip64, 0)
	zip64 = le.AppendUint32(zip64, 0x07064b50)
	zip64 = le.AppendUint32(zip64, 0)
	zip64 = le.AppendUint64(zip64, records*46)
	zip64 = le.AppendUint32(zip64, 1)
	cdOff := uint32(len(zip64) - 0xffff)
	zip64 = le.AppendUint32(zip64, 0x06054b50)
	zip64 = append(zip64, 0, 0, 0, 0, 3, 0, 3, 0)
	zip64 = le.AppendUint32(zip64, 0xffff)
	zip64 = le.AppendUint32(zip64, cdOff)
	zip64 = append(zip64, 0, 0)

	for name, b := range map[string][]byte{
		"its count modulo 2^16": withCount(records % (1 << 16)),
		"a small count":         withCount(3),
		"a zip64 record":        zip64,
	} {
		t.Run(name, func(t *testing.T) {
			path := writePkg(t, b)
			var err error
			allocs := testing.AllocsPerRun(1, func() { _, err = plugins.ReadPackage(path, trustTestKey()) })
			if !errors.Is(err, plugins.ErrPluginSignature) {
				t.Fatalf("err = %v, want ErrPluginSignature", err)
			}
			if allocs > 1000 {
				t.Fatalf("%.0f allocations for %d records: the directory was parsed", allocs, records)
			}
		})
	}
}

// The largest central directory that the entry and path limits allow, with the timestamps that zip
// tools add, is still accepted.
func TestReadPackage_AcceptsFullDirectory(t *testing.T) {
	t.Parallel()
	files := validFiles(t)
	for i := 0; len(files)+1 < plugins.MaxEntries; i++ { // +1: signature.sig
		name := hex.EncodeToString([]byte{byte(i >> 8), byte(i)})
		files[name+strings.Repeat("x", plugins.MaxPathLength-len(name))] = nil
	}
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, e := range entriesOf(files, sign(testKey, files)) {
		f, err := w.CreateHeader(&zip.FileHeader{Name: e.name, Method: zip.Store, Modified: time.Unix(1_700_000_000, 0),
			Extra: make([]byte, 55)}) // and 9 bytes for Modified
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Write(e.data)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	p, err := plugins.ReadPackage(writePkg(t, buf.Bytes()), trustTestKey())
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Files) != plugins.MaxEntries-1 {
		t.Fatalf("%d files, want %d", len(p.Files), plugins.MaxEntries-1)
	}
}

// D-35: the CRC-32 and the sizes of a local header, or of the data descriptor that replaces them,
// match the central directory.
func TestReadPackage_RejectsLocalSumsThatDiffer(t *testing.T) {
	t.Parallel()
	const name = "README.md"
	build := func(flags uint16) (raw []byte, header, desc int) {
		files := validFiles(t)
		var buf bytes.Buffer
		w := zip.NewWriter(&buf)
		for _, e := range entriesOf(files, sign(testKey, files)) {
			n := uint64(len(e.data))
			f, err := w.CreateRaw(&zip.FileHeader{Name: e.name, Method: zip.Store, Flags: flags,
				CRC32: crc32.ChecksumIEEE(e.data), CompressedSize64: n, UncompressedSize64: n})
			if err != nil {
				t.Fatal(err)
			}
			_, _ = f.Write(e.data)
		}
		_ = w.Close()
		raw = buf.Bytes()
		at := bytes.Index(raw, []byte(name)) // first hit: local header
		return raw, at - 30 + 14, at + len(name) + len(files[name]) + 4
	}

	plain, header, _ := build(0)
	streamed, zeroHeader, desc := build(0x8)
	for what, raw := range map[string][]byte{"plain": plain, "streamed": streamed} {
		if _, err := plugins.ReadPackage(writePkg(t, raw), trustTestKey()); err != nil {
			t.Fatalf("%s package: %v", what, err)
		}
	}
	// Some tools fill the header in as well; Info-ZIP writing to a pipe, only the uncompressed size.
	for what, from := range map[string]int{"all sums": 0, "the uncompressed size": 8} {
		filled := slices.Clone(streamed)
		copy(filled[zeroHeader+from:zeroHeader+12], filled[desc+from:])
		if _, err := plugins.ReadPackage(writePkg(t, filled), trustTestKey()); err != nil {
			t.Fatalf("streamed package with %s in the header too: %v", what, err)
		}
	}

	for field, off := range map[string]int{"crc": 0, "compressed size": 4, "uncompressed size": 8} {
		for where, c := range map[string]struct {
			raw []byte
			at  int
		}{
			"header":                 {plain, header},
			"header of a descriptor": {streamed, zeroHeader},
			"descriptor":             {streamed, desc},
		} {
			t.Run(field+" in the "+where, func(t *testing.T) {
				t.Parallel()
				wrong := slices.Clone(c.raw)
				wrong[c.at+off] ^= 0x01
				zero := slices.Clone(c.raw) // right only in the header of a descriptor
				clear(zero[c.at+off : c.at+off+4])
				for _, raw := range [][]byte{wrong, zero} {
					if bytes.Equal(raw, c.raw) {
						continue
					}
					err := mustReject(t, raw, trustTestKey())
					if !strings.Contains(err.Error(), "does not match the central directory") {
						t.Fatalf("err = %v, want a mismatch with the central directory", err)
					}
				}
			})
		}
	}
}

func TestReadPackage_RejectsMalformedArchives(t *testing.T) {
	t.Parallel()
	valid := validZip(t)
	flipAt := func(off int) []byte {
		b := slices.Clone(valid)
		b[off] ^= 0xff
		return b
	}
	sigOff := bytes.Index(valid, []byte(plugins.SignatureFile))
	cases := map[string][]byte{
		"empty file":               {},
		"not a zip":                []byte("definitely not a zip archive, just text"),
		"truncated to half":        valid[:len(valid)/2],
		"truncated by 1 byte":      valid[:len(valid)-1],
		"end record only":          valid[len(valid)-22:],
		"missing end record":       valid[:len(valid)-22],
		"prepended data":           append([]byte("MZ\x90\x00 self-extracting stub "), valid...),
		"trailing data":            append(slices.Clone(valid), []byte("trailing junk")...),
		"trailing zip":             append(slices.Clone(valid), valid...),
		"corrupted first header":   flipAt(0),
		"corrupted signature name": flipAt(sigOff),
		"corrupted end record":     flipAt(len(valid) - 10),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			mustReject(t, raw, trustTestKey())
		})
	}
	t.Run("archive comment", func(t *testing.T) {
		t.Parallel()
		files := validFiles(t)
		var buf bytes.Buffer
		w := zip.NewWriter(&buf)
		for _, e := range entriesOf(files, sign(testKey, files)) {
			f, _ := w.CreateHeader(&zip.FileHeader{Name: e.name, Method: e.method})
			_, _ = f.Write(e.data)
		}
		_ = w.SetComment("hidden payload")
		_ = w.Close()
		mustReject(t, buf.Bytes(), trustTestKey())
	})
	t.Run("corrupted stored data fails CRC", func(t *testing.T) {
		t.Parallel()
		files := validFiles(t)
		es := entriesOf(files, sign(testKey, files))
		for i := range es {
			es[i].method = zip.Store
		}
		raw := buildZip(t, es)
		off := bytes.Index(raw, []byte("# readme"))
		raw[off] = 'X'
		mustReject(t, raw, trustTestKey())
	})
	t.Run("local name differs from central name", func(t *testing.T) {
		t.Parallel()
		raw := slices.Clone(valid)
		off := bytes.Index(raw, []byte("README.md")) // first hit: local header
		copy(raw[off:], "READ/E.md")
		mustReject(t, raw, trustTestKey())
	})
	t.Run("encrypted entry", func(t *testing.T) {
		t.Parallel()
		files := validFiles(t)
		var buf bytes.Buffer
		w := zip.NewWriter(&buf)
		for _, e := range entriesOf(files, sign(testKey, files)) {
			h := &zip.FileHeader{Name: e.name, Method: zip.Store, CRC32: crc32.ChecksumIEEE(e.data),
				CompressedSize64: uint64(len(e.data)), UncompressedSize64: uint64(len(e.data))}
			if e.name == "README.md" {
				h.Flags |= 0x1
			}
			f, _ := w.CreateRaw(h)
			_, _ = f.Write(e.data)
		}
		_ = w.Close()
		mustReject(t, buf.Bytes(), trustTestKey())
	})
	t.Run("unknown compression method", func(t *testing.T) {
		t.Parallel()
		files := validFiles(t)
		var buf bytes.Buffer
		w := zip.NewWriter(&buf)
		w.RegisterCompressor(99, func(out io.Writer) (io.WriteCloser, error) { return nopCloser{out}, nil })
		for _, e := range entriesOf(files, sign(testKey, files)) {
			m := e.method
			if e.name == "README.md" {
				m = 99
			}
			f, _ := w.CreateHeader(&zip.FileHeader{Name: e.name, Method: m})
			_, _ = f.Write(e.data)
		}
		_ = w.Close()
		mustReject(t, buf.Bytes(), trustTestKey())
	})
}

func TestReadPackage_MissingFile(t *testing.T) {
	t.Parallel()
	_, err := plugins.ReadPackage(filepath.Join(t.TempDir(), "nope.luzplugin"), trustTestKey())
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("err = %v, want fs.ErrNotExist", err)
	}
}

func readValid(t *testing.T) *plugins.Package {
	t.Helper()
	p, err := plugins.ReadPackage(writePkg(t, validZip(t)), trustTestKey())
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestExtractTo_RefusesUnverifiedPackages(t *testing.T) {
	t.Parallel()
	for name, p := range map[string]*plugins.Package{
		"nil":           nil,
		"hand-built":    {Files: map[string][]byte{"plugin.json": []byte("{}")}},
		"copied fields": {Manifest: readValid(t).Manifest, Files: readValid(t).Files},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := filepath.Join(t.TempDir(), "out")
			if err := p.ExtractTo(dir); !errors.Is(err, plugins.ErrPluginSignature) {
				t.Fatalf("err = %v, want ErrPluginSignature", err)
			}
			if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("target dir created: %v", err)
			}
		})
	}
}

// TestExtractTo_NeverWritesOutsideTarget mutates a verified package's Files
// (an exported map) with hostile names: ExtractTo rechecks every name and
// writes nothing anywhere.
func TestExtractTo_NeverWritesOutsideTarget(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"../escape.txt", "a/../../escape.txt", "/escape.txt", "..\\escape.txt", "readme.md", "README.md/x"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := readValid(t)
			p.Files[name] = []byte("escaped")
			parent := t.TempDir()
			dir := filepath.Join(parent, "sub", "out")
			if err := os.Mkdir(filepath.Dir(dir), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := p.ExtractTo(dir); !errors.Is(err, plugins.ErrPluginSignature) {
				t.Fatalf("err = %v, want ErrPluginSignature", err)
			}
			var found []string
			_ = filepath.WalkDir(parent, func(p string, d fs.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					found = append(found, p)
				}
				return nil
			})
			if len(found) != 0 {
				t.Fatalf("files written: %v", found)
			}
		})
	}
}

func TestExtractTo_TargetDirRules(t *testing.T) {
	t.Parallel()
	t.Run("existing empty dir is accepted", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		if err := readValid(t).ExtractTo(dir); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("non-empty dir is refused", func(t *testing.T) {
		t.Parallel()
		dir := t.TempDir()
		_ = os.WriteFile(filepath.Join(dir, "keep"), nil, 0o644)
		if err := readValid(t).ExtractTo(dir); err == nil {
			t.Fatal("ExtractTo accepted a non-empty dir")
		}
	})
	t.Run("file is refused", func(t *testing.T) {
		t.Parallel()
		f := filepath.Join(t.TempDir(), "f")
		_ = os.WriteFile(f, nil, 0o644)
		if err := readValid(t).ExtractTo(f); err == nil {
			t.Fatal("ExtractTo accepted a file")
		}
	})
	t.Run("symlinked target is refused", func(t *testing.T) {
		t.Parallel()
		base := t.TempDir()
		real := filepath.Join(base, "real")
		_ = os.Mkdir(real, 0o755)
		link := filepath.Join(base, "link")
		if err := os.Symlink(real, link); err != nil {
			t.Skip("symlinks unsupported:", err)
		}
		if err := readValid(t).ExtractTo(link); err == nil {
			t.Fatal("ExtractTo followed a symlinked target")
		}
	})
	t.Run("missing parent fails", func(t *testing.T) {
		t.Parallel()
		if err := readValid(t).ExtractTo(filepath.Join(t.TempDir(), "a", "b")); err == nil {
			t.Fatal("ExtractTo created missing parents")
		}
	})
	t.Run("file/dir collision is refused before any write", func(t *testing.T) {
		t.Parallel()
		p := readValid(t)
		p.Files["zz/file"] = []byte("x")
		p.Files["zz"] = nil
		dir := filepath.Join(t.TempDir(), "out")
		if err := p.ExtractTo(dir); err == nil {
			t.Fatal("ExtractTo accepted a file/dir collision")
		}
		if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("target dir left behind: %v", err)
		}
	})
}
