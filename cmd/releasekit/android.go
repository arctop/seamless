package main

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The phone app's half of a release (scripts/release/android.sh). The owner's
// Mac builds two things from android/ at the release's commit: the APK that
// goes beside the macOS assets into the tag's draft, and the bundle the owner
// uploads to Google Play by hand. Here is what both are held to before
// anything leaves the Mac, and how the APK joins the one manifest in the
// signed tag (manifest.go): it is one more name there, so release.yml checks
// it, checksums.txt lists it, and the owner's signature covers it, as for
// every macOS asset. The bundle is never an asset: a release that carried it
// would publish a file no phone can install.

// phoneAPK is the APK's release asset for version.
func phoneAPK(version string) string { return "seamless-phone_" + version + "_android.apk" }

// phoneTransparencyCert is the certificate that Google Play's build of
// version is checked against (code transparency): Google never holds its key,
// so it is published here, under the owner's signature, and not only there.
func phoneTransparencyCert(version string) string {
	return "seamless-phone_" + version + "_play-transparency.pem"
}

// phoneAssets are the app's assets of version. A release has both or neither.
func phoneAssets(version string) []string {
	return []string{phoneAPK(version), phoneTransparencyCert(version)}
}

// phoneAssetsWhole refuses a manifest that names one of the app's assets
// without the other.
func phoneAssetsWhole(version string, manifest map[string]string) error {
	var have, lack []string
	for _, name := range phoneAssets(version) {
		if _, ok := manifest[name]; ok {
			have = append(have, name)
		} else {
			lack = append(lack, name)
		}
	}
	if len(have) > 0 && len(lack) > 0 {
		return fmt.Errorf("the tag's manifest names %s without %s", strings.Join(have, ", "), strings.Join(lack, ", "))
	}
	return nil
}

// Android compares two builds of an app by one number, the version code, and
// takes no update whose number is not larger. It has to grow with the
// version, pre-releases included, and stay below Google Play's limit of
// 2,100,000,000. The rule, for a tag vMAJOR.MINOR.PATCH[-STAGE.N]:
//
//	MAJOR * 10,000,000  +  MINOR * 10,000  +  PATCH * 100  +  stage
//
// where stage is N for -alpha.N (1 to 29), 30 + N for -beta.N (1 to 29),
// 60 + N for -rc.N (1 to 38), and 99 for the release itself. So v0.13.2-rc.1
// is 130261 and v0.13.2 is 130299. A tag the rule has no number for is
// refused, never rounded: two builds with one number are two builds a phone
// cannot tell apart. android/RELEASE.md says the same to a reader; this is
// the one place that computes it.
var (
	phoneTagRe  = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-([0-9A-Za-z.-]+))?$`)
	phoneStages = []struct {
		name        string
		first, most int
	}{{"alpha", 0, 29}, {"beta", 30, 29}, {"rc", 60, 38}}
)

const (
	phoneMostMajor, phoneMostMinor, phoneMostPatch = 209, 999, 99
	phoneFinal                                     = 99
	playMostCode                                   = 2_100_000_000
)

// phoneVersion is the version name and version code of the app for tag.
func phoneVersion(tag string) (name string, code int, err error) {
	name, err = versionOf(tag)
	if err != nil {
		return "", 0, err
	}
	m := phoneTagRe.FindStringSubmatch(tag)
	if m == nil {
		return "", 0, fmt.Errorf("%s has no Android version code: a number in it starts with a zero", tag)
	}
	var parts [3]int
	for i, most := range []int{phoneMostMajor, phoneMostMinor, phoneMostPatch} {
		n, err := strconv.Atoi(m[i+1])
		if err != nil || n > most {
			return "", 0, fmt.Errorf("%s has no Android version code: the rule ends at v%d.%d.%d (cmd/releasekit/android.go)",
				tag, phoneMostMajor, phoneMostMinor, phoneMostPatch)
		}
		parts[i] = n
	}
	stage := phoneFinal
	if m[4] != "" {
		if stage, err = phoneStage(m[4]); err != nil {
			return "", 0, fmt.Errorf("%s has no Android version code: %w", tag, err)
		}
	}
	return name, parts[0]*10_000_000 + parts[1]*10_000 + parts[2]*100 + stage, nil
}

func phoneStage(pre string) (int, error) {
	word, num, _ := strings.Cut(pre, ".")
	for _, s := range phoneStages {
		if s.name != word {
			continue
		}
		n, err := strconv.Atoi(num)
		if err != nil || n < 1 || n > s.most || strconv.Itoa(n) != num {
			return 0, fmt.Errorf("-%s is not -%s.1 to -%s.%d", pre, s.name, s.name, s.most)
		}
		return s.first + n, nil
	}
	return 0, fmt.Errorf("-%s is not -alpha.N, -beta.N or -rc.N", pre)
}

// phoneWant is what a built app must be.
type phoneWant struct {
	ID, VersionName string
	VersionCode     int
	Permissions     []string // sorted
	Cert            string   // the signing certificate's SHA-256, bare hex
}

// phoneBuilt is what a tool read out of a built app.
type phoneBuilt struct {
	ID, VersionName, VersionCode string
	Debuggable, TestOnly         bool
	Permissions                  []string
}

// readPhoneWant puts together what tag's app with the application id is held
// to. permissions is android/store/permissions.txt: one permission a line,
// the reason after a #, {id} standing for the application id.
func readPhoneWant(tag, id, cert string, permissions []byte) (phoneWant, error) {
	name, code, err := phoneVersion(tag)
	if err != nil {
		return phoneWant{}, err
	}
	if strings.HasPrefix(id, "com.example") || strings.Contains(id, "placeholder") {
		return phoneWant{}, fmt.Errorf("the application id %s is a placeholder: the owner chooses it, in android/gradle.properties", id)
	}
	digest, err := certDigest(cert)
	if err != nil {
		return phoneWant{}, err
	}
	w := phoneWant{ID: id, VersionName: name, VersionCode: code, Cert: digest}
	for n, line := range strings.Split(string(permissions), "\n") {
		permission, reason, _ := strings.Cut(line, "#")
		permission = strings.TrimSpace(permission)
		if permission == "" {
			continue
		}
		if strings.TrimSpace(reason) == "" {
			return phoneWant{}, fmt.Errorf("permissions line %d: %s has no reason after a #", n+1, permission)
		}
		w.Permissions = append(w.Permissions, strings.ReplaceAll(permission, "{id}", id))
	}
	slices.Sort(w.Permissions)
	return w, nil
}

var certDigestRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// certDigest is a certificate's SHA-256 as bare lowercase hex, from either
// spelling the tools print (keytool's has colons and capitals).
func certDigest(s string) (string, error) {
	d := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(s), ":", ""))
	if !certDigestRe.MatchString(d) {
		return "", fmt.Errorf("%q is not the SHA-256 of a certificate", s)
	}
	return d, nil
}

var (
	badgingPackageRe    = regexp.MustCompile(`^package: name='([^']*)' versionCode='([^']*)' versionName='([^']*)'`)
	badgingPermissionRe = regexp.MustCompile(`^uses-(?:implied-)?permission[a-z0-9-]*: name='([^']*)'`)
)

// parseBadging reads what `aapt2 dump badging` prints of an APK.
func parseBadging(raw []byte) (phoneBuilt, error) {
	var b phoneBuilt
	packages := 0
	for line := range strings.SplitSeq(string(raw), "\n") {
		switch {
		case strings.HasPrefix(line, "package:"):
			m := badgingPackageRe.FindStringSubmatch(line)
			if m == nil {
				return b, fmt.Errorf("a package line this does not know: %q", line)
			}
			b.ID, b.VersionCode, b.VersionName = m[1], m[2], m[3]
			packages++
		case strings.HasPrefix(line, "application-debuggable"):
			b.Debuggable = true
		case strings.HasPrefix(line, "testOnly"):
			b.TestOnly = true
		case strings.HasPrefix(line, "uses-") && strings.Contains(line, "permission"):
			m := badgingPermissionRe.FindStringSubmatch(line)
			if m == nil {
				return b, fmt.Errorf("a permission line this does not know: %q", line)
			}
			b.Permissions = append(b.Permissions, m[1])
		}
	}
	if packages != 1 {
		return b, fmt.Errorf("%d package lines, want one: this is not `aapt2 dump badging` of an APK", packages)
	}
	return b, nil
}

const androidNS = "http://schemas.android.com/apk/res/android"

// parseBundleManifest reads the manifest `bundletool dump manifest` prints of
// a bundle.
func parseBundleManifest(raw []byte) (phoneBuilt, error) {
	var b phoneBuilt
	dec := xml.NewDecoder(bytes.NewReader(raw))
	manifests := 0
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return b, fmt.Errorf("the bundle's manifest: %w", err)
		}
		el, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		attr := func(space, name string) string {
			for _, a := range el.Attr {
				if a.Name.Space == space && a.Name.Local == name {
					return a.Value
				}
			}
			return ""
		}
		switch name := el.Name.Local; {
		case name == "manifest":
			manifests++
			b.ID = attr("", "package")
			b.VersionCode, b.VersionName = attr(androidNS, "versionCode"), attr(androidNS, "versionName")
		case name == "application":
			b.Debuggable = b.Debuggable || (attr(androidNS, "debuggable") != "" && attr(androidNS, "debuggable") != "false")
			b.TestOnly = b.TestOnly || (attr(androidNS, "testOnly") != "" && attr(androidNS, "testOnly") != "false")
		case strings.HasPrefix(name, "uses-permission"):
			b.Permissions = append(b.Permissions, attr(androidNS, "name"))
		}
	}
	if manifests != 1 {
		return b, fmt.Errorf("%d manifests, want one: this is not `bundletool dump manifest` of a bundle", manifests)
	}
	return b, nil
}

// checkPhone holds a built app to what the release wants of it.
func checkPhone(want phoneWant, got phoneBuilt) error {
	var errs []error
	wrong := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }
	if got.ID != want.ID {
		wrong("the application id is %s, want %s", got.ID, want.ID)
	}
	if got.VersionName != want.VersionName {
		wrong("the version name is %s, the tag's is %s", got.VersionName, want.VersionName)
	}
	if code := strconv.Itoa(want.VersionCode); got.VersionCode != code {
		wrong("the version code is %s, the tag's is %s", got.VersionCode, code)
	}
	if got.Debuggable {
		wrong("it is debuggable: anyone with a cable reads what it holds")
	}
	if got.TestOnly {
		wrong("it is marked for tests only")
	}
	seen := map[string]bool{}
	for _, p := range got.Permissions {
		seen[p] = true
		if !slices.Contains(want.Permissions, p) {
			wrong("it asks for %s, which android/store/permissions.txt does not list with its reason", p)
		}
	}
	for _, p := range want.Permissions {
		if !seen[p] {
			wrong("it does not ask for %s, which android/store/permissions.txt lists: take the line out, and the store's answer with it", p)
		}
	}
	return errors.Join(errs...)
}

var (
	apksignerSchemeRe = regexp.MustCompile(`(?m)^Verified using (v[0-9.]+) scheme \([^)]*\): (true|false)$`)
	apksignerCountRe  = regexp.MustCompile(`(?m)^Number of signers: ([0-9]+)$`)
	apksignerCertRe   = regexp.MustCompile(`(?m)certificate SHA-256 digest: ([0-9a-f]{64})$`)
	keytoolCertRe     = regexp.MustCompile(`(?m)^\s*SHA256: ([0-9A-F:]+)$`)
)

// checkAPKSignature reads what `apksigner verify --verbose --print-certs
// --min-sdk-version 24` prints. The version is below the app's own because
// from Android 9 on apksigner looks at the v3 signature and says "false" of a
// v2 one it did not read.
func checkAPKSignature(want phoneWant, raw []byte) error {
	var errs []error
	schemes := map[string]string{}
	for _, m := range apksignerSchemeRe.FindAllSubmatch(raw, -1) {
		schemes[string(m[1])] = string(m[2])
	}
	for _, s := range []string{"v2", "v3"} {
		if schemes[s] != "true" {
			errs = append(errs, fmt.Errorf("no valid %s signature", s))
		}
	}
	if m := apksignerCountRe.FindSubmatch(raw); m == nil || string(m[1]) != "1" {
		errs = append(errs, errors.New("not exactly one signer"))
	}
	certs := apksignerCertRe.FindAllSubmatch(raw, -1)
	if len(certs) == 0 {
		errs = append(errs, errors.New("no signing certificate"))
	}
	for _, m := range certs {
		if string(m[1]) != want.Cert {
			errs = append(errs, fmt.Errorf("signed by the certificate %s, want %s", m[1], want.Cert))
		}
	}
	return errors.Join(errs...)
}

// checkBundleSignature reads what `keytool -printcert -jarfile` prints of a
// bundle: one signer, one certificate, the upload key's.
func checkBundleSignature(want phoneWant, raw []byte) error {
	certs := keytoolCertRe.FindAllSubmatch(raw, -1)
	if len(certs) != 1 {
		return fmt.Errorf("%d certificates sign the bundle, want one", len(certs))
	}
	got, err := certDigest(string(certs[0][1]))
	if err != nil {
		return err
	}
	if got != want.Cert {
		return fmt.Errorf("signed by the certificate %s, want %s", got, want.Cert)
	}
	return nil
}

// The hand-over from scripts/release/android.sh to scripts/release/macos.sh:
// the folder android.sh leaves holds assets/ and handover.txt, which it writes
// last, once everything has passed:
//
//	tag vX.Y.Z
//	commit <the full hash the app was built from>
//	<sha256>  <asset>
//	<sha256>  <asset>
//
// handOver copies the assets into out, macos.sh's own, only when the tag and
// the commit are the ones being released and every byte is the one that was
// checked. From there on they are assets like the others: in the manifest, on
// the draft, in the tag.
func handOver(tag, commit, from, out string) ([]string, error) {
	version, err := versionOf(tag)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(filepath.Join(from, "handover.txt"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%s holds an app that scripts/release/android.sh did not finish: run it again, or remove the folder for a release without the app", from)
	}
	if err != nil {
		return nil, err
	}
	head, rest, _ := strings.Cut(string(raw), "\n")
	if head != "tag "+tag {
		return nil, fmt.Errorf("%s holds the app of another release (%q, not tag %s)", from, head, tag)
	}
	head, _, _ = strings.Cut(rest, "\n")
	if built := strings.TrimPrefix(head, "commit "); built != commit {
		return nil, fmt.Errorf("the app in %s was built from %s, and this release is %s: run scripts/release/android.sh %s again", from, built, commit, tag)
	}
	sums, err := parseManifest(raw)
	if err != nil {
		return nil, err
	}
	names := phoneAssets(version)
	if len(sums) != len(names) {
		return nil, fmt.Errorf("%s names %d assets, want %s", from, len(sums), strings.Join(names, " and "))
	}
	bodies := make([][]byte, len(names))
	for i, name := range names {
		if bodies[i], err = os.ReadFile(filepath.Join(from, "assets", name)); err != nil {
			return nil, err
		}
		if got := sha256Hex(bodies[i]); got != sums[name] {
			return nil, fmt.Errorf("%s changed after scripts/release/android.sh checked it (sha256 %s, was %q)", name, got, sums[name])
		}
	}
	written := make([]string, len(names))
	for i, name := range names {
		written[i] = filepath.Join(out, name)
		if err := os.WriteFile(written[i], bodies[i], 0o644); err != nil {
			return nil, err
		}
	}
	return written, nil
}
