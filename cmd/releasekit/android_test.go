package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

// The version code is the one number Android compares, so it has to grow
// along every order a version can take, pre-releases included.
func TestPhoneVersion_Grows(t *testing.T) {
	last, lastTag := 0, "nothing"
	for _, tag := range []string{
		"v0.0.1-alpha.1", "v0.0.1", "v0.12.1", "v0.13.0-alpha.1", "v0.13.0-alpha.2", "v0.13.0-alpha.10", "v0.13.0-alpha.29",
		"v0.13.0-beta.1", "v0.13.0-beta.29", "v0.13.0-rc.1", "v0.13.0-rc.2", "v0.13.0-rc.38", "v0.13.0",
		"v0.13.1-alpha.1", "v0.13.1", "v0.13.99", "v0.14.0-alpha.1", "v0.14.0", "v0.100.0", "v0.999.99", "v1.0.0-alpha.1", "v1.0.0",
		"v2.0.0-rc.1", "v10.0.0", "v209.999.99",
	} {
		name, code, err := phoneVersion(tag)
		require.NoError(t, err, tag)
		require.Equal(t, strings.TrimPrefix(tag, "v"), name)
		require.Greater(t, code, last, "%s after %s", tag, lastTag)
		require.LessOrEqual(t, code, playMostCode, tag)
		last, lastTag = code, tag
	}
}

func TestPhoneVersion_IsTheDocumentedRule(t *testing.T) {
	doc, err := os.ReadFile(filepath.Join(repoRoot, "android", "RELEASE.md"))
	require.NoError(t, err)
	for tag, want := range map[string]int{"v0.13.2-rc.1": 130261, "v0.13.2": 130299, "v1.0.0-alpha.3": 10000003, "v1.0.0-beta.3": 10000033} {
		_, code, err := phoneVersion(tag)
		require.NoError(t, err)
		require.Equal(t, want, code, tag)
		require.Contains(t, string(doc), fmt.Sprintf("| `%s` | %d |", tag, want), "android/RELEASE.md's examples")
	}
}

func TestPhoneVersion_Refuses(t *testing.T) {
	for tag, want := range map[string]string{
		"v0.13":                     "is not a release tag",
		"0.13.0":                    "is not a release tag",
		"v210.0.0":                  "the rule ends at v209.999.99",
		"v0.1000.0":                 "the rule ends at v209.999.99",
		"v0.0.100":                  "the rule ends at v209.999.99",
		"v0.013.0":                  "starts with a zero",
		"v0.13.0-rc":                "-rc is not -rc.1 to -rc.38",
		"v0.13.0-rc1":               "-rc1 is not -alpha.N, -beta.N or -rc.N",
		"v0.13.0-rc.0":              "-rc.0 is not -rc.1 to -rc.38",
		"v0.13.0-rc.01":             "-rc.01 is not",
		"v0.13.0-rc.39":             "-rc.39 is not",
		"v0.13.0-rc.1.2":            "-rc.1.2 is not",
		"v0.13.0-alpha.30":          "-alpha.30 is not -alpha.1 to -alpha.29",
		"v0.13.0-dev.1":             "-dev.1 is not -alpha.N",
		"v99999999999999999999.0.0": "the rule ends at",
	} {
		_, _, err := phoneVersion(tag)
		require.ErrorContains(t, err, want, tag)
	}
}

const (
	phoneID    = "org.example.phone"
	phoneCert  = "e0b7a31822ade4eefc25ce558643736d8c891f38381f4ec468c3bd6c7fc0443c"
	otherCert  = "47669cc880389a6877b7a041682fda7e2af8c329ffe45104d55a32294c26861d"
	phonePerms = "# a comment\n\nandroid.permission.INTERNET  # talks to the owner's server\n{id}.OWN  # its own\n"

	// aapt2's and apksigner's words of build-tools 36.0.0, shortened.
	goodBadging = `package: name='org.example.phone' versionCode='130099' versionName='0.13.0' platformBuildVersionName='17' platformBuildVersionCode='37' compileSdkVersion='37' compileSdkVersionCodename='17'
minSdkVersion:'30'
targetSdkVersion:'37'
uses-permission: name='android.permission.INTERNET'
uses-permission: name='org.example.phone.OWN'
application-label:'Example'
application: label='Example' icon='res/E4.xml'
launchable-activity: name='com.arctop.seamless.phone.MainActivity'  label='' icon=''
uses-library-not-required:'androidx.window.extensions'
`
	goodSignature = `Verifies
Verified using v1 scheme (JAR signing): false
Verified using v2 scheme (APK Signature Scheme v2): true
Verified using v3 scheme (APK Signature Scheme v3): true
Verified using v3.1 scheme (APK Signature Scheme v3.1): false
Verified using v4 scheme (APK Signature Scheme v4): false
Verified for SourceStamp: false
Number of signers: 1
Signer #1 certificate DN: CN=Example
Signer #1 certificate SHA-256 digest: ` + phoneCert + `
Signer #1 certificate SHA-1 digest: e60a413e7fc11d8a7bbfd16afbec45ce216c380d
Signer #1 public key SHA-256 digest: 2020230a9ac19228044a6cc80031025e0328ac0dd6b76dc99b5db0275d96d122
`
	goodManifest = `<manifest xmlns:android="http://schemas.android.com/apk/res/android" android:versionCode="130099" android:versionName="0.13.0" package="org.example.phone">
  <uses-permission android:name="android.permission.INTERNET"/>
  <uses-permission android:name="org.example.phone.OWN"/>
  <application android:allowBackup="false"><activity android:name="a.B" android:exported="true"/></application>
</manifest>
`
	goodPrintcert = `Signer #1:

Certificate #1:
Owner: CN=Example
Certificate fingerprints:
	 SHA1: 7C:B5:A8:11:BB:30:79:70:0F:4F:3A:C9:8E:E1:3E:9B:EA:2E:D8:E6
	 SHA256: E0:B7:A3:18:22:AD:E4:EE:FC:25:CE:55:86:43:73:6D:8C:89:1F:38:38:1F:4E:C4:68:C3:BD:6C:7F:C0:44:3C
Signature algorithm name: SHA256withRSA
`
)

// checkBuilt runs check-apk or check-bundle over the texts, as the script does.
func checkBuilt(t *testing.T, cmd, id, cert, perms, facts, signature string) (string, error) {
	t.Helper()
	dir := draft(t, map[string]string{"permissions.txt": perms, "facts": facts, "signature": signature})
	flag := "-badging"
	if cmd == "check-bundle" {
		flag = "-manifest"
	}
	var out strings.Builder
	err := run([]string{cmd, "-tag", "v0.13.0", "-id", id, "-cert", cert, "-permissions", filepath.Join(dir, "permissions.txt"),
		flag, filepath.Join(dir, "facts"), "-signature", filepath.Join(dir, "signature")}, &out)
	return out.String(), err
}

func TestCheckPhone_TakesARelease(t *testing.T) {
	for cmd, in := range map[string][2]string{"check-apk": {goodBadging, goodSignature}, "check-bundle": {goodManifest, goodPrintcert}} {
		out, err := checkBuilt(t, cmd, phoneID, phoneCert, phonePerms, in[0], in[1])
		require.NoError(t, err, cmd)
		require.Equal(t, "org.example.phone 0.13.0 (version code 130099), signed as expected, permissions: 2\n", out)
	}
	// The digest as keytool spells it is the same digest.
	_, err := checkBuilt(t, "check-apk", phoneID, " "+strings.ToUpper(phoneCert[:2])+":"+phoneCert[2:]+"\n", phonePerms, goodBadging, goodSignature)
	require.NoError(t, err)
}

func TestCheckPhone_Refuses(t *testing.T) {
	type in struct{ cmd, id, cert, perms, facts, signature string }
	apk := func(change func(*in)) in {
		i := in{"check-apk", phoneID, phoneCert, phonePerms, goodBadging, goodSignature}
		change(&i)
		return i
	}
	bundle := func(change func(*in)) in {
		i := in{"check-bundle", phoneID, phoneCert, phonePerms, goodManifest, goodPrintcert}
		change(&i)
		return i
	}
	swap := func(s *string, old, now string) {
		require.Contains(t, *s, old)
		*s = strings.Replace(*s, old, now, 1)
	}
	for _, tc := range []struct {
		name string
		in   in
		want string
	}{
		{"another application id", apk(func(i *in) { i.id = "org.example.other"; i.perms = phonePerms }), "the application id is org.example.phone, want org.example.other"},
		{"a placeholder id", apk(func(i *in) { i.id = "com.example.seamless.placeholder" }), "is a placeholder"},
		{"another version name", apk(func(i *in) { swap(&i.facts, "versionName='0.13.0'", "versionName='0.0.0-dev'") }), "the version name is 0.0.0-dev, the tag's is 0.13.0"},
		{"another version code", apk(func(i *in) { swap(&i.facts, "'130099'", "'1'") }), "the version code is 1, the tag's is 130099"},
		{"debuggable", apk(func(i *in) { i.facts += "application-debuggable\n" }), "debuggable"},
		{"tests only", apk(func(i *in) { i.facts += "testOnly='-1'\n" }), "for tests only"},
		{"a new permission", apk(func(i *in) { i.facts += "uses-permission: name='android.permission.CAMERA' maxSdkVersion='40'\n" }), "it asks for android.permission.CAMERA, which"},
		{"a new permission of another form", apk(func(i *in) { i.facts += "uses-permission-sdk-23: name='android.permission.CAMERA'\n" }), "it asks for android.permission.CAMERA, which"},
		{"an implied permission", apk(func(i *in) {
			i.facts += "uses-implied-permission: name='android.permission.READ_PHONE_STATE' reason='targetSdkVersion < 4'\n"
		}), "it asks for android.permission.READ_PHONE_STATE"},
		{"a permission line of no known form", apk(func(i *in) { i.facts += "uses-permission name=x\n" }), "a permission line this does not know"},
		{"a permission gone", apk(func(i *in) { swap(&i.facts, "uses-permission: name='android.permission.INTERNET'\n", "") }), "it does not ask for android.permission.INTERNET"},
		{"a permission with no reason", apk(func(i *in) { i.perms += "android.permission.CAMERA\n" }), "android.permission.CAMERA has no reason"},
		{"no v2", apk(func(i *in) { swap(&i.signature, "Scheme v2): true", "Scheme v2): false") }), "no valid v2 signature"},
		{"no v3", apk(func(i *in) { swap(&i.signature, "Scheme v3): true", "Scheme v3): false") }), "no valid v3 signature"},
		{"two signers", apk(func(i *in) { swap(&i.signature, "signers: 1", "signers: 2") }), "not exactly one signer"},
		{"another certificate", apk(func(i *in) { swap(&i.signature, phoneCert, otherCert) }), "signed by the certificate " + otherCert},
		{"a second certificate", apk(func(i *in) { i.signature += "Source Stamp Signer certificate SHA-256 digest: " + otherCert + "\n" }), "signed by the certificate " + otherCert},
		{"no signature at all", apk(func(i *in) { i.signature = "DOES NOT VERIFY\n" }), "no signing certificate"},
		{"an expected certificate that is none", apk(func(i *in) { i.cert = "abc" }), "is not the SHA-256 of a certificate"},
		{"no badging", apk(func(i *in) { i.facts = "x\n" }), "0 package lines"},

		{"a bundle with another id", bundle(func(i *in) { swap(&i.facts, `package="org.example.phone"`, `package="org.example.phone.free"`) }), "the application id is org.example.phone.free"},
		{"a bundle of another version", bundle(func(i *in) { swap(&i.facts, "130099", "130098") }), "the version code is 130098"},
		{"a debuggable bundle", bundle(func(i *in) { swap(&i.facts, "<application ", `<application android:debuggable="true" `) }), "debuggable"},
		{"a bundle for tests", bundle(func(i *in) { swap(&i.facts, "<application ", `<application android:testOnly="true" `) }), "for tests only"},
		{"a bundle with a new permission", bundle(func(i *in) {
			swap(&i.facts, "  <application", "  <uses-permission-sdk-23 android:name=\"android.permission.CAMERA\"/>\n  <application")
		}), "it asks for android.permission.CAMERA"},
		{"a bundle signed by another key", bundle(func(i *in) { swap(&i.signature, "E0:B7", "E0:B8") }), "signed by the certificate e0b8"},
		{"a bundle with two signers", bundle(func(i *in) { i.signature += goodPrintcert }), "2 certificates sign the bundle"},
		{"an unsigned bundle", bundle(func(i *in) { i.signature = "Not a signed jar file\n" }), "0 certificates sign the bundle"},
		{"no manifest", bundle(func(i *in) { i.facts = "" }), "0 manifests"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := checkBuilt(t, tc.in.cmd, tc.in.id, tc.in.cert, tc.in.perms, tc.in.facts, tc.in.signature)
			require.ErrorContains(t, err, tc.want)
			require.Empty(t, out)
		})
	}
}

const (
	appAPK  = "seamless-phone_0.9.0_android.apk"
	appCert = "seamless-phone_0.9.0_play-transparency.pem"
)

func with(assets map[string]string, more ...string) map[string]string {
	m := map[string]string{}
	for k, v := range assets {
		m[k] = v
	}
	for i := 0; i < len(more); i += 2 {
		m[more[i]] = more[i+1]
	}
	return m
}

// The app is two more names in the one manifest: what the tag names, the
// draft must hold, and the bundle for Google Play is never one of them.
func TestCheckDarwin_ThePhoneApp(t *testing.T) {
	cfg := repoConfig(t)
	mac := []string{line(amd64Archive, "amd64 bytes"), line(arm64Archive, "arm64 bytes"), line(approverZip, "approver bytes")}
	both := append([]string{line(appAPK, "apk"), line(appCert, "cert")}, mac...)
	checked, err := checkDarwin(cfg, "v0.9.0", tagObject(both...), draft(t, with(goodAssets, appAPK, "apk", appCert, "cert")))
	require.NoError(t, err)
	require.Len(t, checked, 5)

	const bundle = "seamless-phone_0.9.0_play.aab"
	for _, tc := range []struct {
		name  string
		lines []string
		files map[string]string
		want  string
	}{
		{"an APK the tag does not name", mac, with(goodAssets, appAPK, "apk"), "the draft holds " + appAPK + ", which the tag's manifest does not name"},
		{"an APK swapped on the draft", both, with(goodAssets, appAPK, "other", appCert, "cert"), "the draft's " + appAPK + " has sha256"},
		{"an APK gone from the draft", both, with(goodAssets, appCert, "cert"), "the draft lacks " + appAPK},
		{"an APK without the certificate", both[:1:1], with(nil, appAPK, "apk"), "names " + appAPK + " without " + appCert},
		{"the store's bundle", append([]string{line(bundle, "aab")}, both...), with(goodAssets, appAPK, "apk", appCert, "cert", bundle, "aab"), "names " + bundle + ", which is no macOS asset"},
		{"another version's APK", append([]string{line("seamless-phone_0.8.0_android.apk", "apk")}, mac...), with(goodAssets, "seamless-phone_0.8.0_android.apk", "apk"), "which is no macOS asset of v0.9.0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := checkDarwin(cfg, "v0.9.0", tagObject(tc.lines...), draft(t, tc.files))
			require.ErrorContains(t, err, tc.want)
		})
	}
}

// What the owner signs vouches for the app only as the tag does.
func TestCheckDraft_ThePhoneApp(t *testing.T) {
	cfg := repoConfig(t)
	fine := func(_, _ []byte, _ string) error { return nil }
	mac := []string{line(amd64Archive, "amd64 bytes"), line(arm64Archive, "arm64 bytes")}
	app := append([]string{line(appAPK, "apk"), line(appCert, "cert")}, mac...)
	sums := func(lines []string) []byte { return []byte(strings.Join(lines, "\n") + "\n") }

	names, err := checkDraft(cfg, "v0.9.0", tagObject(app...), sums(app), nil, fine)
	require.NoError(t, err)
	require.Contains(t, names, appAPK)
	_, err = checkDraft(cfg, "v0.9.0", tagObject(mac...), sums(app), nil, fine)
	require.ErrorContains(t, err, "checksums.txt lists "+appAPK+", a phone asset the tag's manifest does not name")
	_, err = checkDraft(cfg, "v0.9.0", tagObject(app...), sums(mac), nil, fine)
	require.ErrorContains(t, err, "checksums.txt does not list "+appAPK)
}

// android.sh's folder, as macos.sh takes it.
func handedOver(t *testing.T, record string, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	if record != "" {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "handover.txt"), []byte(record), 0o644))
	}
	require.NoError(t, os.Mkdir(filepath.Join(dir, "assets"), 0o755))
	for name, body := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, "assets", name), []byte(body), 0o644))
	}
	return dir
}

func TestHandOver(t *testing.T) {
	const commit = "0123456789abcdef0123456789abcdef01234567"
	sums := line(appAPK, "apk") + "\n" + line(appCert, "cert") + "\n"
	record := "tag v0.9.0\ncommit " + commit + "\n" + sums
	files := map[string]string{appAPK: "apk", appCert: "cert"}

	out := draft(t, goodAssets)
	written, err := handOver("v0.9.0", commit, handedOver(t, record, files), out)
	require.NoError(t, err)
	require.Equal(t, []string{filepath.Join(out, appAPK), filepath.Join(out, appCert)}, written)
	// And from here on it is an asset like the others.
	_, err = checkDarwin(repoConfig(t), "v0.9.0", tagObject(append(strings.Split(strings.TrimSpace(sums), "\n"),
		line(amd64Archive, "amd64 bytes"), line(arm64Archive, "arm64 bytes"), line(approverZip, "approver bytes"))...), out)
	require.NoError(t, err)

	for _, tc := range []struct {
		name, record string
		files        map[string]string
		want         string
	}{
		{"a run that did not finish", "", files, "did not finish"},
		{"another release's", strings.Replace(record, "v0.9.0", "v0.8.0", 1), files, "the app of another release"},
		{"another commit's", strings.Replace(record, "commit 0", "commit 1", 1), files, "was built from 1123456789"},
		{"a commit in a later line only", "tag v0.9.0\n" + sums + "commit " + commit + "\n", files, "was built from"},
		{"changed since", record, with(files, appAPK, "other"), appAPK + " changed after"},
		{"half of it", "tag v0.9.0\ncommit " + commit + "\n" + line(appAPK, "apk") + "\n", files, "names 1 assets"},
		{"something else in it", strings.Replace(record, appCert, "other.pem", 1), files, appCert + " changed after"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := t.TempDir()
			_, err := handOver("v0.9.0", commit, handedOver(t, tc.record, tc.files), out)
			require.ErrorContains(t, err, tc.want)
			left, err := os.ReadDir(out)
			require.NoError(t, err)
			require.Empty(t, left, "nothing is taken over in part")
		})
	}
}

// The repository's own list reads: every permission has its reason.
func TestPhonePermissions_TheRepositorysList(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(repoRoot, "android", "store", "permissions.txt"))
	require.NoError(t, err)
	want, err := readPhoneWant("v0.13.0", phoneID, phoneCert, raw)
	require.NoError(t, err)
	require.Contains(t, want.Permissions, phoneID+".DYNAMIC_RECEIVER_NOT_EXPORTED_PERMISSION")
}

// The store cuts nothing off: a text over its limit is refused in the console,
// on the day of the release.
func TestPhoneListing_FitsTheStore(t *testing.T) {
	for name, most := range map[string]int{"short-description.txt": 80, "full-description.txt": 4000} {
		raw, err := os.ReadFile(filepath.Join(repoRoot, "android", "store", name))
		require.NoError(t, err)
		text := strings.TrimSpace(string(raw))
		require.NotEmpty(t, text, name)
		require.LessOrEqual(t, utf8.RuneCountInString(text), most, name)
		require.Contains(t, strings.ToLower(text), "seamless server", "%s says what the app needs", name)
	}
}
