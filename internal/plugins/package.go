package plugins

import (
	"archive/zip"
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/benyallan/luz-writer/internal/platform/fsutil"
)

// ErrPluginSignature is wrapped by every ReadPackage rejection of a package's
// content: a malformed or hostile archive, a missing or bad signature, an
// unknown or mismatched publisher key, an invalid plugin.json. Bridges map it
// to ERR_PLUGIN_SIGNATURE. Entry names that would leave the package root
// also wrap fsutil.ErrPathTraversal.
var ErrPluginSignature = errors.New("plugin package signature verification failed")

// TrustStore resolves a publisher key by its fingerprint, the
// publisher.publicKeyFingerprint of plugin.json ("sha256:<64 lowercase hex>").
type TrustStore interface {
	PublicKey(fingerprint string) (ed25519.PublicKey, bool)
}

// Package is a .luzplugin whose signature ReadPackage verified. Files holds
// every regular file of the archive by its slash path, plugin.json included
// and signature.sig excluded.
type Package struct {
	Manifest PluginManifest
	Files    map[string][]byte

	verified bool
}

// Well-known package entries.
const (
	ManifestFile  = "plugin.json"
	SignatureFile = "signature.sig"
)

// Package limits. ReadPackage enforces them on the bytes it actually reads
// and decompresses, never on the sizes an archive header claims.
const (
	// MaxPackageFileSize caps the .luzplugin file itself.
	MaxPackageFileSize = 64 << 20
	// MaxUncompressedSize caps the sum of every entry once decompressed.
	MaxUncompressedSize = 50 << 20
	// MaxEntrySize caps one entry once decompressed.
	MaxEntrySize = 20 << 20
	// MaxManifestSize caps plugin.json, which is decoded before the signature is checked: at
	// MaxEntrySize that takes seconds (LW-313).
	MaxManifestSize = 1 << 20
	// MaxEntries caps the number of archive entries, directories included.
	MaxEntries = 2048
	// MaxPathLength caps an entry name in bytes.
	MaxPathLength = 240
)

const (
	localHeaderSig    = 0x04034b50
	localHeaderLen    = 30
	dataDescSig       = 0x08074b50
	dirEndSig         = 0x06054b50
	dirEndLen         = 22
	dirHeaderLen      = 46
	zip64LocatorSig   = 0x07064b50
	zip64LocatorLen   = 20
	flagEncrypted     = 0x1
	flagDataDesc      = 0x8
	dataDescLen       = 12 // crc32, compressed size, uncompressed size (no zip64)
	dataDescSigLen    = 4
	fingerprintScheme = "sha256:"
)

// maxDirSize caps the central directory, which archive/zip parses whole, at several times its size
// in memory, before the entries can be counted (LW-160). It has room for MaxEntries of the longest
// name, each with 64 bytes for the timestamps and owner ids that common zip tools add.
const maxDirSize = MaxEntries * (dirHeaderLen + MaxPathLength + 64)

// ReadPackage reads the .luzplugin at path into memory, checks its archive
// structure, verifies its signature against the publisher key found in trust
// and returns the verified package. Nothing is written to disk.
//
// Signed bytes: signature.sig holds the 64 raw bytes of
// ed25519.Sign(key, SHA-256(L)), where L is one line "<path>\x00<sha256hex>\n"
// for plugin.json followed by one such line for every other regular file
// except signature.sig, sorted by path bytewise; <sha256hex> is the lowercase
// hex SHA-256 of the file content. Directory entries are not signed.
//
// The publisher key is trust.PublicKey(manifest.publisher.publicKeyFingerprint)
// and must hash to that fingerprint: "sha256:" + hex(SHA-256(32-byte key)).
//
// Archive rules (every violation wraps ErrPluginSignature):
//   - at most MaxPackageFileSize bytes, MaxEntries entries, MaxEntrySize per
//     decompressed entry (MaxManifestSize for plugin.json) and
//     MaxUncompressedSize in total;
//   - no prepended, interleaved or trailing bytes and no archive comment:
//     local entries start at offset 0 and are contiguous, the central
//     directory follows them and the end record closes the file; zip64,
//     encryption and methods other than store/deflate are rejected; each
//     local header repeats the central directory name;
//   - only regular files and directories (no symlinks or other modes);
//   - entry names are relative slash paths of segments made of
//     [A-Za-z0-9._-], none "." or "..", none ending in ".", no Windows
//     device names; names must be unique ignoring ASCII case and a file may
//     not also be a directory;
//   - plugin.json and signature.sig exist; plugin.json passes ParseManifest
//     and its entrypoints name files of the package. Its rules are checked
//     after the signature, as that runs the templates of its options.
func ReadPackage(path string, trust TrustStore) (*Package, error) {
	raw, err := readCapped(path)
	if err != nil {
		return nil, err
	}
	files, err := readArchive(raw)
	if err != nil {
		return nil, err
	}
	return verifyFiles(files, trust)
}

// ExtractTo writes the package files below dir. dir must not exist or be an
// empty directory; its parent must exist. Files are created exclusively
// through an *os.Root, so nothing is written outside dir even if Files was
// altered after ReadPackage. On failure a dir created by ExtractTo is
// removed. Only packages returned by ReadPackage are accepted.
func (p *Package) ExtractTo(dir string) (err error) {
	if p == nil || !p.verified {
		return fmt.Errorf("%w: package was not verified by ReadPackage", ErrPluginSignature)
	}
	names := make([]string, 0, len(p.Files))
	for name := range p.Files {
		names = append(names, name)
	}
	slices.Sort(names)
	if err := checkNames(names, nil); err != nil {
		return err
	}

	created, err := prepareDir(dir)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil && created {
			_ = os.RemoveAll(dir)
		}
	}()

	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("plugins: extract: %w", err)
	}
	defer root.Close()

	for _, name := range names {
		if d := path.Dir(name); d != "." {
			if err := root.MkdirAll(d, 0o755); err != nil {
				return extractErr(name, err)
			}
		}
		f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return extractErr(name, err)
		}
		_, werr := f.Write(p.Files[name])
		cerr := f.Close()
		if err := errors.Join(werr, cerr); err != nil {
			return extractErr(name, err)
		}
	}
	return nil
}

func extractErr(name string, err error) error {
	if strings.Contains(err.Error(), "path escapes from parent") {
		return fmt.Errorf("plugins: extract %q: %w: %w", name, fsutil.ErrPathTraversal, err)
	}
	return fmt.Errorf("plugins: extract %q: %w", name, err)
}

// prepareDir creates dir, or accepts it when it is an existing empty
// directory. It reports whether it created dir.
func prepareDir(dir string) (bool, error) {
	err := os.Mkdir(dir, 0o755)
	if err == nil {
		return true, nil
	}
	if !errors.Is(err, fs.ErrExist) {
		return false, fmt.Errorf("plugins: extract: %w", err)
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return false, fmt.Errorf("plugins: extract: %w", err)
	}
	if !fi.IsDir() {
		return false, fmt.Errorf("plugins: extract: %s is not a directory", dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false, fmt.Errorf("plugins: extract: %w", err)
	}
	if len(entries) > 0 {
		return false, fmt.Errorf("plugins: extract: target directory is not empty")
	}
	return false, nil
}

func sigErr(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrPluginSignature}, args...)...)
}

// readCapped reads at most MaxPackageFileSize bytes of path and rejects a
// longer file.
func readCapped(name string) ([]byte, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, fmt.Errorf("plugins: open package: %w", err)
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, MaxPackageFileSize+1))
	if err != nil {
		return nil, fmt.Errorf("plugins: read package: %w", err)
	}
	if len(raw) > MaxPackageFileSize {
		return nil, sigErr("package is larger than %d bytes", MaxPackageFileSize)
	}
	return raw, nil
}

// readArchive checks the archive layout and returns every regular file with
// its decompressed content.
func readArchive(raw []byte) (map[string][]byte, error) {
	cdStart, entries, err := checkDirEnd(raw)
	if err != nil {
		return nil, err
	}
	// ErrInsecurePath (GODEBUG zipinsecurepath=0) comes with a usable
	// reader; checkNames applies a stricter grammar below.
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) {
		return nil, sigErr("unreadable archive: %w", err)
	}
	if len(zr.File) != entries {
		return nil, sigErr("archive end record lists %d entries, central directory has %d", entries, len(zr.File))
	}
	if err := checkLayout(raw, zr.File, cdStart); err != nil {
		return nil, err
	}

	var fileNames, dirNames []string
	regular := make([]*zip.File, 0, len(zr.File))
	for _, f := range zr.File {
		if err := checkEntry(f); err != nil {
			return nil, err
		}
		if strings.HasSuffix(f.Name, "/") {
			dirNames = append(dirNames, strings.TrimSuffix(f.Name, "/"))
			continue
		}
		fileNames = append(fileNames, f.Name)
		regular = append(regular, f)
	}
	if err := checkNames(fileNames, dirNames); err != nil {
		return nil, err
	}

	files := make(map[string][]byte, len(regular))
	var total int64
	for _, f := range regular {
		limit := min(int64(MaxEntrySize), MaxUncompressedSize-total)
		data, err := readEntry(f, limit)
		if err != nil {
			return nil, err
		}
		total += int64(len(data))
		files[f.Name] = data
	}
	return files, nil
}

// checkDirEnd requires the end of central directory record to close the
// file with no comment, no zip64 markers and the central directory right
// before it, and the directory to be within the limits. It returns the central
// directory offset and the entry count, which the directory itself may contradict.
func checkDirEnd(raw []byte) (int, int, error) {
	if len(raw) < dirEndLen {
		return 0, 0, sigErr("archive is truncated")
	}
	end := len(raw) - dirEndLen
	rec := raw[end:]
	if binary.LittleEndian.Uint32(rec[0:]) != dirEndSig {
		return 0, 0, sigErr("archive does not end with an end of central directory record (truncated, trailing data or comment)")
	}
	disk := binary.LittleEndian.Uint16(rec[4:])
	cdDisk := binary.LittleEndian.Uint16(rec[6:])
	onDisk := binary.LittleEndian.Uint16(rec[8:])
	total := binary.LittleEndian.Uint16(rec[10:])
	cdSize := binary.LittleEndian.Uint32(rec[12:])
	cdOff := binary.LittleEndian.Uint32(rec[16:])
	comment := binary.LittleEndian.Uint16(rec[20:])
	switch {
	case comment != 0:
		return 0, 0, sigErr("archive comment is not allowed")
	case disk != 0 || cdDisk != 0 || onDisk != total:
		return 0, 0, sigErr("multi-disk archives are not allowed")
	case total == 0xffff || cdSize == 0xffffffff || cdOff == 0xffffffff,
		// archive/zip may follow the locator to other values than the ones checked here.
		end >= zip64LocatorLen && binary.LittleEndian.Uint32(raw[end-zip64LocatorLen:]) == zip64LocatorSig:
		return 0, 0, sigErr("zip64 archives are not allowed")
	case uint64(cdOff)+uint64(cdSize) != uint64(end):
		return 0, 0, sigErr("unexpected bytes around the central directory")
	case total > MaxEntries:
		return 0, 0, sigErr("archive has %d entries, limit is %d", total, MaxEntries)
	case cdSize > maxDirSize:
		return 0, 0, sigErr("central directory has %d bytes, limit is %d", cdSize, maxDirSize)
	}
	return int(cdOff), int(total), nil
}

// checkLayout walks the local entries from offset 0 and requires them to be
// contiguous, to match the central directory and to end where it starts.
func checkLayout(raw []byte, files []*zip.File, cdStart int) error {
	ordered := slices.Clone(files)
	offsets := make(map[*zip.File]int64, len(files))
	for _, f := range ordered {
		off, err := f.DataOffset()
		if err != nil {
			return sigErr("entry %q: %w", f.Name, err)
		}
		offsets[f] = off
	}
	slices.SortFunc(ordered, func(a, b *zip.File) int {
		switch {
		case offsets[a] < offsets[b]:
			return -1
		case offsets[a] > offsets[b]:
			return 1
		}
		return 0
	})

	pos := 0
	for _, f := range ordered {
		if pos+localHeaderLen > cdStart {
			return sigErr("entry %q: local header outside the entry area", f.Name)
		}
		h := raw[pos : pos+localHeaderLen]
		if binary.LittleEndian.Uint32(h[0:]) != localHeaderSig {
			return sigErr("unexpected bytes at offset %d (prepended or interleaved data)", pos)
		}
		flags := binary.LittleEndian.Uint16(h[6:])
		method := binary.LittleEndian.Uint16(h[8:])
		nameLen := int(binary.LittleEndian.Uint16(h[26:]))
		extraLen := int(binary.LittleEndian.Uint16(h[28:]))
		nameStart := pos + localHeaderLen
		dataStart := nameStart + nameLen + extraLen
		if int64(dataStart) != offsets[f] || dataStart > cdStart {
			return sigErr("entry %q: local header does not match the central directory", f.Name)
		}
		if string(raw[nameStart:nameStart+nameLen]) != f.Name || flags != f.Flags || method != f.Method {
			return sigErr("entry %q: local header does not match the central directory", f.Name)
		}
		// With a data descriptor the values follow the data, and the header may leave any at zero.
		if !sameSums(h[14:], f, flags&flagDataDesc != 0) {
			return sigErr("entry %q: a CRC or size in the local header does not match the central directory (zip64 is not allowed)", f.Name)
		}
		if f.CompressedSize64 > uint64(cdStart-dataStart) {
			return sigErr("entry %q: data overruns the central directory", f.Name)
		}
		pos = dataStart + int(f.CompressedSize64)
		if flags&flagDataDesc != 0 {
			if pos+dataDescSigLen <= cdStart && binary.LittleEndian.Uint32(raw[pos:]) == dataDescSig {
				pos += dataDescSigLen
			}
			pos += dataDescLen
			if pos > cdStart {
				return sigErr("entry %q: data descriptor overruns the central directory", f.Name)
			}
			if !sameSums(raw[pos-dataDescLen:], f, false) {
				return sigErr("entry %q: data descriptor does not match the central directory", f.Name)
			}
		}
	}
	if pos != cdStart {
		return sigErr("unexpected bytes before the central directory")
	}
	return nil
}

// sameSums reports whether b starts with the CRC-32, compressed size and uncompressed size that the
// central directory gives for f, as a local header and a data descriptor store them. With zeroOK
// each of them may be zero instead.
func sameSums(b []byte, f *zip.File, zeroOK bool) bool {
	for i, want := range []uint64{uint64(f.CRC32), f.CompressedSize64, f.UncompressedSize64} {
		got := uint64(binary.LittleEndian.Uint32(b[4*i:]))
		if got != want && !(zeroOK && got == 0) {
			return false
		}
	}
	return true
}

// checkEntry rejects entries that are neither a plain regular file nor a
// plain directory, encrypted entries and unknown compression methods.
func checkEntry(f *zip.File) error {
	switch {
	case f.Flags&flagEncrypted != 0:
		return sigErr("entry %q: encrypted entries are not allowed", f.Name)
	case f.Method != zip.Store && f.Method != zip.Deflate:
		return sigErr("entry %q: compression method %d is not allowed", f.Name, f.Method)
	}
	mode := f.Mode()
	if mode&(fs.ModeSetuid|fs.ModeSetgid|fs.ModeSticky) != 0 {
		return sigErr("entry %q: setuid, setgid and sticky bits are not allowed", f.Name)
	}
	if strings.HasSuffix(f.Name, "/") {
		if !mode.IsDir() || mode.Type()&^fs.ModeDir != 0 || f.UncompressedSize64 != 0 || f.CompressedSize64 > 2 {
			return sigErr("entry %q: malformed directory entry", f.Name)
		}
		return nil
	}
	if !mode.IsRegular() {
		return sigErr("entry %q: only regular files are allowed, got mode %v", f.Name, mode.Type())
	}
	if f.UncompressedSize64 > MaxEntrySize {
		return sigErr("entry %q: declares %d bytes, limit is %d", f.Name, f.UncompressedSize64, MaxEntrySize)
	}
	return nil
}

// readEntry decompresses f, reading at most limit bytes; a longer entry is
// rejected whatever its header claims. archive/zip checks the CRC-32 and the
// declared size at EOF.
func readEntry(f *zip.File, limit int64) ([]byte, error) {
	rc, err := f.Open()
	if err != nil {
		return nil, sigErr("entry %q: %w", f.Name, err)
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, limit+1))
	if err != nil {
		return nil, sigErr("entry %q: %w", f.Name, err)
	}
	if int64(len(data)) > limit {
		return nil, sigErr("entry %q: decompressed size exceeds the limit (%d bytes per entry, %d in total)", f.Name, MaxEntrySize, MaxUncompressedSize)
	}
	if uint64(len(data)) != f.UncompressedSize64 {
		return nil, sigErr("entry %q: decompressed size %d does not match the declared %d", f.Name, len(data), f.UncompressedSize64)
	}
	return data, nil
}

// checkNames validates every name and rejects duplicates ignoring ASCII case
// as well as a name used both as a file and as a directory.
func checkNames(files, dirs []string) error {
	fileKeys := make(map[string]string, len(files))
	for _, n := range files {
		if err := checkEntryName(n); err != nil {
			return err
		}
		k := strings.ToLower(n)
		if prev, ok := fileKeys[k]; ok {
			return sigErr("duplicate entry %q (also %q)", n, prev)
		}
		fileKeys[k] = n
	}
	dirKeys := map[string]bool{}
	for _, d := range dirs {
		if err := checkEntryName(d); err != nil {
			return err
		}
		dirKeys[strings.ToLower(d)] = true
	}
	for _, n := range files {
		k := strings.ToLower(n)
		if dirKeys[k] {
			return sigErr("entry %q is both a file and a directory", n)
		}
		for i := strings.IndexByte(k, '/'); i >= 0; i = nextSlash(k, i) {
			if prev, ok := fileKeys[k[:i]]; ok {
				return sigErr("entry %q is both a file and a directory", prev)
			}
		}
	}
	return nil
}

func nextSlash(s string, i int) int {
	j := strings.IndexByte(s[i+1:], '/')
	if j < 0 {
		return -1
	}
	return i + 1 + j
}

// checkEntryName enforces the portable entry-name grammar of ReadPackage.
func checkEntryName(name string) error {
	traversal := func(reason string) error {
		return fmt.Errorf("%w: %w: entry %q %s", ErrPluginSignature, fsutil.ErrPathTraversal, name, reason)
	}
	switch {
	case name == "":
		return sigErr("empty entry name")
	case len(name) > MaxPathLength:
		return sigErr("entry name longer than %d bytes", MaxPathLength)
	case strings.ContainsRune(name, 0):
		return traversal("contains NUL")
	case strings.ContainsRune(name, '\\'):
		return traversal("contains a backslash")
	case strings.HasPrefix(name, "/"):
		return traversal("is absolute")
	case strings.Contains(name, ":"):
		return traversal("contains a colon (drive letter or stream)")
	}
	for seg := range strings.SplitSeq(name, "/") {
		switch {
		case seg == "..":
			return traversal("contains \"..\"")
		case seg == "" || seg == ".":
			return traversal("is not a clean relative path")
		case strings.HasSuffix(seg, "."):
			return sigErr("entry %q: segment %q ends with a dot", name, seg)
		case isWindowsDevice(seg):
			return sigErr("entry %q: segment %q is a reserved device name", name, seg)
		}
		for _, c := range []byte(seg) {
			if !isNameByte(c) {
				return sigErr("entry %q: byte %q is not allowed (use [A-Za-z0-9._-])", name, c)
			}
		}
	}
	return nil
}

func isNameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-'
}

func isWindowsDevice(seg string) bool {
	base, _, _ := strings.Cut(strings.ToUpper(seg), ".")
	switch base {
	case "CON", "PRN", "AUX", "NUL":
		return true
	}
	if len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) {
		return base[3] >= '0' && base[3] <= '9'
	}
	return false
}

// verifyFiles checks the manifest and the signature of an archive's files.
func verifyFiles(files map[string][]byte, trust TrustStore) (*Package, error) {
	manifestBytes, ok := files[ManifestFile]
	if !ok {
		return nil, sigErr("%s is missing", ManifestFile)
	}
	sig, ok := files[SignatureFile]
	if !ok {
		return nil, sigErr("package is unsigned: %s is missing", SignatureFile)
	}
	if len(sig) != ed25519.SignatureSize {
		return nil, sigErr("%s must hold %d raw bytes, got %d", SignatureFile, ed25519.SignatureSize, len(sig))
	}
	// Only decoded here: checking it runs the templates in it, so that waits for the signature.
	m, err := decodeManifest(manifestBytes)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrPluginSignature, err)
	}
	fp := m.Publisher.PublicKeyFingerprint
	if trust == nil {
		return nil, sigErr("no trust store")
	}
	key, ok := trust.PublicKey(fp)
	if !ok {
		return nil, sigErr("unknown publisher key %s", fp)
	}
	if len(key) != ed25519.PublicKeySize {
		return nil, sigErr("publisher key %s has %d bytes, want %d", fp, len(key), ed25519.PublicKeySize)
	}
	if subtle.ConstantTimeCompare([]byte(KeyFingerprint(key)), []byte(fp)) != 1 {
		return nil, sigErr("trusted key does not hash to fingerprint %s", fp)
	}

	signed := make(map[string][]byte, len(files)-1)
	for name, data := range files {
		if name != SignatureFile {
			signed[name] = data
		}
	}
	digest := PackageDigest(signed)
	if !ed25519.Verify(key, digest[:], sig) {
		return nil, sigErr("signature does not match the package content and publisher key")
	}
	if err := ValidateManifest(m); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrPluginSignature, err)
	}

	for field, ep := range map[string]string{"entrypoints.backend": m.Entrypoints.Backend, "entrypoints.frontend": m.Entrypoints.Frontend} {
		if _, ok := signed[ep]; ep != "" && !ok {
			return nil, sigErr("%s %q is not in the package", field, ep)
		}
	}
	return &Package{Manifest: m, Files: signed, verified: true}, nil
}

// KeyFingerprint returns the publisher fingerprint of key:
// "sha256:" + lowercase hex of SHA-256 over the 32 raw key bytes.
func KeyFingerprint(key ed25519.PublicKey) string {
	sum := sha256.Sum256(key)
	return fingerprintScheme + hex.EncodeToString(sum[:])
}

// PackageDigest returns the SHA-256 that signature.sig signs for files, the
// package files without signature.sig (see ReadPackage): one line
// "<path>\x00<sha256hex>\n" for plugin.json, then one per other file sorted
// by path bytewise. A signing tool calls ed25519.Sign(priv, digest[:]).
func PackageDigest(files map[string][]byte) [sha256.Size]byte {
	names := make([]string, 0, len(files))
	for name := range files {
		if name != ManifestFile {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	if _, ok := files[ManifestFile]; ok {
		names = append([]string{ManifestFile}, names...)
	}
	h := sha256.New()
	for _, name := range names {
		sum := sha256.Sum256(files[name])
		h.Write([]byte(name))
		h.Write([]byte{0})
		h.Write([]byte(hex.EncodeToString(sum[:])))
		h.Write([]byte{'\n'})
	}
	var out [sha256.Size]byte
	copy(out[:], h.Sum(nil))
	return out
}
