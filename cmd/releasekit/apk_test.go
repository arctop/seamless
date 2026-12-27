package main

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// apkOf packs name, body pairs as Android's build does: sizes in front.
func apkOf(t *testing.T, pairs ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for i := 0; i < len(pairs); i += 2 {
		body := []byte(pairs[i+1])
		f, err := w.CreateRaw(&zip.FileHeader{Name: pairs[i], Method: zip.Store, CRC32: crc32.ChecksumIEEE(body),
			CompressedSize64: uint64(len(body)), UncompressedSize64: uint64(len(body))})
		require.NoError(t, err)
		_, err = f.Write(body)
		require.NoError(t, err)
	}
	require.NoError(t, w.Close())
	return buf.Bytes()
}

type sigValue struct {
	id   uint32
	body string
}

// signedAPK puts a signing block and gap in front of raw's directory, the way
// apksigner does.
func signedAPK(t *testing.T, raw []byte, gap string, values ...sigValue) []byte {
	t.Helper()
	le := binary.LittleEndian
	end := bytes.LastIndex(raw, []byte("PK\x05\x06"))
	require.GreaterOrEqual(t, end, 0)
	dir := int(le.Uint32(raw[end+16:]))
	var body []byte
	for _, v := range values {
		body = le.AppendUint64(body, uint64(4+len(v.body)))
		body = le.AppendUint32(body, v.id)
		body = append(body, v.body...)
	}
	size := uint64(len(body) + 24)
	block := append(le.AppendUint64([]byte(gap), size), body...)
	block = append(le.AppendUint64(block, size), sigBlockMagic...)
	out := append(append(bytes.Clone(raw[:dir]), block...), raw[dir:]...)
	le.PutUint32(out[len(block)+end+16:], uint32(dir+len(block)))
	return out
}

var (
	v2 = sigValue{0x7109871a, "two"}
	v3 = sigValue{0xf05368c0, "three"}
)

func TestCompareAPKs(t *testing.T) {
	plain := apkOf(t, "classes.dex", "code\x00\x00", "AndroidManifest.xml", "manifest\x00")
	signed := signedAPK(t, plain, "\x00\x00\x00", v2, v3, sigValue{0x42726577, "\x00\x00\x00\x00"})

	// The signed APK is still one a zip reader opens: the fixture is right.
	_, err := zip.NewReader(bytes.NewReader(signed), int64(len(signed)))
	require.NoError(t, err)

	sum, heldA, heldB, err := compareAPKs(signed, plain)
	require.NoError(t, err)
	require.Equal(t, sha256Hex(plain), sum, "without its signature it is the very file that was signed")
	require.Equal(t, []string{"v2 signature", "v3 signature", "padding"}, heldA)
	require.Nil(t, heldB)
	_, _, _, err = compareAPKs(signed, signedAPK(t, plain, "", v3))
	require.NoError(t, err)

	for _, tc := range []struct {
		name  string
		other []byte
		want  string
	}{
		{"another file's bytes", apkOf(t, "classes.dex", "evil\x00\x00", "AndroidManifest.xml", "manifest\x00"), "classes.dex (6 bytes, 6 bytes)"},
		{"a shorter file", apkOf(t, "classes.dex", "code\x00\x00", "AndroidManifest.xml", "manifest"), "AndroidManifest.xml (9 bytes, 8 bytes)"},
		{"one file more", apkOf(t, "classes.dex", "code\x00\x00", "AndroidManifest.xml", "manifest\x00", "classes2.dex", "x"), "only in the second: classes2.dex"},
		{"one file less", apkOf(t, "classes.dex", "code\x00\x00"), "only in the first: AndroidManifest.xml"},
		{"another order", apkOf(t, "AndroidManifest.xml", "manifest\x00", "classes.dex", "code\x00\x00"), "packed another way"},
		{"something else in the signing block", signedAPK(t, plain, "", v3, sigValue{0x01020304, "payload"}), "a value 0x01020304 that is no signature"},
		{"a second signer for newer phones", signedAPK(t, plain, "", v2, v3, sigValue{0x1b93ad61, "other"}), "a v3.1 signature"},
		{"something in the padding", signedAPK(t, plain, "", v3, sigValue{0x42726577, "payload"}), "padding is not empty"},
		{"something before the signing block", signedAPK(t, plain, "payload", v3), "7 bytes between the last file and the directory belong to nothing"},
		{"too much before the signing block", signedAPK(t, plain, string(make([]byte, 4096)), v3), "4096 bytes between"},
		{"no APK", []byte("text"), "not an APK"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, _, err := compareAPKs(signed, tc.other)
			require.ErrorContains(t, err, tc.want)
		})
	}
}

// An APK is a download: whatever is broken in it is an error, never a panic,
// and never equal to the one it was made from.
func TestUnsignedAPK_ABrokenFileIsAnError(t *testing.T) {
	plain := apkOf(t, "classes.dex", "code", "AndroidManifest.xml", "manifest")
	signed := signedAPK(t, plain, "", v2, v3)
	for n := range signed {
		content, _, err := unsignedAPK(signed[:n])
		require.Error(t, err, "cut at %d", n)
		require.Nil(t, content)
	}
	for at := range signed {
		for _, flip := range []byte{0x01, 0x80, 0xff} {
			broken := bytes.Clone(signed)
			broken[at] ^= flip
			content, _, err := unsignedAPK(broken)
			if err == nil && bytes.Equal(content, plain) {
				// Only inside a signature's own bytes, which are what is left out.
				start := bytes.Index(signed, []byte(sigBlockMagic))
				require.Less(t, at, start, "a change at %d went unseen", at)
				require.Greater(t, at, bytes.Index(signed, []byte("manifest")), "a change at %d went unseen", at)
			}
		}
	}
}

// What scripts/release/android-build.sh and android-compare.sh read.
func TestPhoneCommands_Output(t *testing.T) {
	var out strings.Builder
	require.NoError(t, run([]string{"android-version", "-tag", "v0.13.2-rc.1"}, &out))
	require.Equal(t, "0.13.2-rc.1 130261\n", out.String())

	plain := apkOf(t, "classes.dex", "code")
	dir := draft(t, map[string]string{"a.apk": string(signedAPK(t, plain, "", v2, v3)), "b.apk": string(plain), "c.apk": string(apkOf(t, "classes.dex", "evil"))})
	a, b, c := filepath.Join(dir, "a.apk"), filepath.Join(dir, "b.apk"), filepath.Join(dir, "c.apk")
	out.Reset()
	require.NoError(t, run([]string{"compare-apk", a, b}, &out))
	require.Equal(t, a+": v2 signature, v3 signature\n"+b+": unsigned\nequal but for the signing block (sha256 without it: "+sha256Hex(plain)+")\n"+
		"this says nothing about who signed it: checksums.txt and the owner's signature over it do\n", out.String())
	out.Reset()
	require.Error(t, run([]string{"compare-apk", a, c}, &out))
	require.Empty(t, out.String())
	require.ErrorContains(t, run([]string{"compare-apk", a}, &out), "name two APKs")
}
