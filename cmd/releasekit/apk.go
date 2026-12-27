package main

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Comparing a published APK with one built from the tagged source. The
// signature of an APK is a block between its last file and its directory
// (APK Signature Scheme v2 and later); everything else is the source's. So
// the two are the same app exactly when they are the same bytes once that
// block, and the padding in front of it, are taken out.

const (
	zipDirEnd     = 0x06054b50 // end of central directory
	zipDirEntry   = 0x02014b50
	zipLocalEntry = 0x04034b50
	sigBlockMagic = "APK Sig Block 42"
)

// The values a signing block may hold. Android reads no other, and an app
// could: anything else is something the source does not account for.
// sigBlockV31 is the v3.1 signature: a second signer, which Android 13 and
// later trust and older phones never see. This project writes none, so an APK
// that has one was signed by somebody else, whatever its files are.
const sigBlockV31 = 0x1b93ad61

var sigBlockIDs = map[uint32]string{
	0x7109871a: "v2 signature",
	0xf05368c0: "v3 signature",
	0x42726577: "padding",
}

// unsignedAPK is raw without its signing block: byte for byte the APK that
// was signed. held names what the block held; it is nil for an APK with none.
func unsignedAPK(raw []byte) (content []byte, held []string, err error) {
	le := binary.LittleEndian
	end := -1
	for i := len(raw) - 22; i >= 0 && i >= len(raw)-22-0xffff; i-- {
		if le.Uint32(raw[i:]) == zipDirEnd && i+22+int(le.Uint16(raw[i+20:])) == len(raw) {
			end = i
			break
		}
	}
	if end < 0 {
		return nil, nil, errors.New("not an APK: no end of a zip directory")
	}
	dir, dirSize := int(le.Uint32(raw[end+16:])), int(le.Uint32(raw[end+12:]))
	if dir > end || dir+dirSize != end {
		return nil, nil, errors.New("not an APK: its zip directory is not where its end says")
	}

	// The end of the last file, from the directory: what is behind it is no
	// file's.
	files := 0
	for at := dir; at < end; {
		if at+46 > end || le.Uint32(raw[at:]) != zipDirEntry {
			return nil, nil, errors.New("not an APK: a broken zip directory")
		}
		if le.Uint16(raw[at+8:])&8 != 0 {
			return nil, nil, errors.New("a file with its size behind it, which Android's build does not write")
		}
		size, local := int(le.Uint32(raw[at+20:])), int(le.Uint32(raw[at+42:]))
		if local+30 > dir || le.Uint32(raw[local:]) != zipLocalEntry {
			return nil, nil, errors.New("not an APK: the zip directory names a file that is not there")
		}
		stop := local + 30 + int(le.Uint16(raw[local+26:])) + int(le.Uint16(raw[local+28:])) + size
		if stop > dir {
			return nil, nil, errors.New("not an APK: a file runs into the zip directory")
		}
		files = max(files, stop)
		at += 46 + int(le.Uint16(raw[at+28:])) + int(le.Uint16(raw[at+30:])) + int(le.Uint16(raw[at+32:]))
	}

	block := dir
	if dir >= files+32 && string(raw[dir-16:dir]) == sigBlockMagic {
		size := le.Uint64(raw[dir-24:])
		if size < 24 || size > uint64(dir-files-8) || le.Uint64(raw[dir-int(size)-8:]) != size {
			return nil, nil, errors.New("a broken signing block")
		}
		block = dir - int(size) - 8
		for at := block + 8; at < dir-24; {
			if at+12 > dir-24 {
				return nil, nil, errors.New("a broken signing block")
			}
			n := le.Uint64(raw[at:])
			if n < 4 || n > uint64(dir-24-at-8) {
				return nil, nil, errors.New("a broken signing block")
			}
			id := le.Uint32(raw[at+8:])
			if id == sigBlockV31 {
				return nil, nil, errors.New("the signing block holds a v3.1 signature, a second signer for Android 13 and later, and this project writes none")
			}
			name, ok := sigBlockIDs[id]
			if !ok {
				return nil, nil, fmt.Errorf("the signing block holds a value 0x%08x that is no signature", id)
			}
			if name == "padding" && !allZero(raw[at+12:at+8+int(n)]) {
				return nil, nil, errors.New("the signing block's padding is not empty")
			}
			held = append(held, name)
			at += 8 + int(n)
		}
	}
	if gap := raw[files:block]; len(gap) >= 4096 || !allZero(gap) {
		return nil, nil, fmt.Errorf("%d bytes between the last file and the directory belong to nothing", len(gap))
	}

	content = slices.Concat(raw[:files], raw[dir:])
	le.PutUint32(content[len(content)-(len(raw)-end)+16:], uint32(files))
	return content, held, nil
}

func allZero(b []byte) bool {
	for _, c := range b {
		if c != 0 {
			return false
		}
	}
	return true
}

// compareAPKs says whether two APKs are the same app: equal byte for byte but
// for their signatures. It returns the sha256 both share, and what each one's
// signing block held; else an error that names the files that differ.
func compareAPKs(a, b []byte) (sum string, heldA, heldB []string, err error) {
	ca, heldA, err := unsignedAPK(a)
	if err != nil {
		return "", nil, nil, fmt.Errorf("the first APK: %w", err)
	}
	cb, heldB, err := unsignedAPK(b)
	if err != nil {
		return "", nil, nil, fmt.Errorf("the second APK: %w", err)
	}
	if bytes.Equal(ca, cb) {
		return sha256Hex(ca), heldA, heldB, nil
	}
	return "", nil, nil, fmt.Errorf("the two APKs differ in more than their signatures:\n%s", strings.Join(apkDifferences(ca, cb), "\n"))
}

// apkDifferences names what differs, file by file.
func apkDifferences(a, b []byte) []string {
	type file struct {
		crc  uint32
		size uint64
	}
	list := func(raw []byte) (names []string, files map[string]file, err error) {
		z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
		if err != nil {
			return nil, nil, err
		}
		files = map[string]file{}
		for _, f := range z.File {
			names = append(names, f.Name)
			files[f.Name] = file{f.CRC32, f.UncompressedSize64}
		}
		return names, files, nil
	}
	namesA, filesA, errA := list(a)
	namesB, filesB, errB := list(b)
	if err := errors.Join(errA, errB); err != nil {
		return []string{"  " + err.Error()}
	}
	var out []string
	for _, n := range namesA {
		switch other, ok := filesB[n]; {
		case !ok:
			out = append(out, "  only in the first: "+n)
		case other != filesA[n]:
			out = append(out, fmt.Sprintf("  %s (%d bytes, %d bytes)", n, filesA[n].size, other.size))
		}
	}
	for _, n := range namesB {
		if _, ok := filesA[n]; !ok {
			out = append(out, "  only in the second: "+n)
		}
	}
	if len(out) == 0 {
		at := 0
		for at < min(len(a), len(b)) && a[at] == b[at] {
			at++
		}
		out = append(out, fmt.Sprintf("  the same files, packed another way (the first difference is at byte %d)", at))
	}
	return out
}
