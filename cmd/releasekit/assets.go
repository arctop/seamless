package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

// vouchers are the release's own signatures and bundles: the assets that
// vouch for others, so checksums.txt cannot list them. Every other asset is
// in it.
var vouchers = []string{
	"checksums.txt", "checksums.txt.pem", "checksums.txt.sig", "checksums.txt.sigstore.json", "checksums.txt.sshsig",
	"install.sigstore.json", "install.ps1.sigstore.json",
}

// checkAssets holds the bytes of a whole draft, downloaded into dir, to
// checksums: every name it lists is there with its sha256, and nothing else is
// but the vouchers. release.yml holds the macOS and phone assets to the tag
// before it signs; whoever may write to the repository can still swap an asset
// of a draft after that, and the owner's signature is over checksums.txt
// alone. This is the look at the bytes themselves, when the owner signs
// (sign.sh) and right before the release is published.
func checkAssets(checksums []byte, dir string) (int, error) {
	listed := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(checksums))
	for n := 1; sc.Scan(); n++ {
		if sc.Text() == "" {
			continue
		}
		m := manifestLineRe.FindStringSubmatch(sc.Text())
		if m == nil {
			return 0, fmt.Errorf("checksums.txt line %d is not a sha256sum line: %q", n, sc.Text())
		}
		if _, dup := listed[m[2]]; dup {
			return 0, fmt.Errorf("checksums.txt lists %s twice", m[2])
		}
		listed[m[2]] = m[1]
	}
	if err := sc.Err(); err != nil {
		return 0, err
	}
	if len(listed) == 0 {
		return 0, errors.New("checksums.txt lists nothing")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, err
	}
	var errs []error
	have := map[string]bool{}
	for _, e := range entries {
		have[e.Name()] = true
		switch want, ok := listed[e.Name()]; {
		case !e.Type().IsRegular():
			errs = append(errs, fmt.Errorf("the draft's %s is not a regular file", e.Name()))
		case !ok && !slices.Contains(vouchers, e.Name()):
			errs = append(errs, fmt.Errorf("the draft holds %s, which checksums.txt does not list", e.Name()))
		case ok:
			got, err := fileSHA256(filepath.Join(dir, e.Name()))
			if err != nil {
				return 0, err
			}
			if got != want {
				errs = append(errs, fmt.Errorf("the draft's %s has sha256 %s, checksums.txt says %s", e.Name(), got, want))
			}
		}
	}
	for _, name := range sortedKeys(listed) {
		if !have[name] {
			errs = append(errs, fmt.Errorf("the draft lacks %s, which checksums.txt lists", name))
		}
	}
	return len(listed), errors.Join(errs...)
}
