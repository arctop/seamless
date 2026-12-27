package main

import (
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// bundletool signs the bundle's code with the transparency key, and it is
// handed that key store's password. It comes from the Gradle home, where the
// build that ran before it may write. So scripts/release/android.sh runs a
// copy of it: every jar on its classpath, each held here to the sha256 that
// the release's commit has for it, in a folder the build cannot write to.

// jarSums reads android/gradle/verification-metadata.xml: file name to the
// sha256 values it lists for a file of that name.
func jarSums(metadata []byte) (map[string][]string, error) {
	var doc struct {
		Components []struct {
			Artifacts []struct {
				Name   string `xml:"name,attr"`
				SHA256 []struct {
					Value string `xml:"value,attr"`
				} `xml:"sha256"`
			} `xml:"artifact"`
		} `xml:"components>component"`
	}
	if err := xml.Unmarshal(metadata, &doc); err != nil {
		return nil, fmt.Errorf("verification-metadata.xml: %w", err)
	}
	sums := map[string][]string{}
	for _, c := range doc.Components {
		for _, a := range c.Artifacts {
			for _, s := range a.SHA256 {
				sums[a.Name] = append(sums[a.Name], strings.ToLower(s.Value))
			}
		}
	}
	if len(sums) == 0 {
		return nil, errors.New("verification-metadata.xml lists no sha256")
	}
	return sums, nil
}

// bundletoolJars copies the jars of classpath into out, which must not exist,
// and returns the classpath of the copies. A jar that metadata does not list
// with the sha256 it has is refused, and so is a classpath without bundletool.
func bundletoolJars(metadata []byte, classpath, out string) (string, error) {
	sums, err := jarSums(metadata)
	if err != nil {
		return "", err
	}
	classpath = strings.TrimSpace(classpath)
	if classpath == "" {
		return "", errors.New("bundletool's classpath is empty")
	}
	if err := os.Mkdir(out, 0o700); err != nil {
		return "", err
	}
	var copies []string
	found := false
	for i, jar := range strings.Split(classpath, string(os.PathListSeparator)) {
		name := filepath.Base(jar)
		body, err := os.ReadFile(jar)
		if err != nil {
			return "", err
		}
		if got := sha256Hex(body); !slices.Contains(sums[name], got) {
			return "", fmt.Errorf("%s has sha256 %s, which android/gradle/verification-metadata.xml does not list for it", jar, got)
		}
		found = found || strings.HasPrefix(name, "bundletool-")
		// Numbered: two libraries may ship a file of one name.
		dst := filepath.Join(out, fmt.Sprintf("%03d-%s", i, name))
		if err := os.WriteFile(dst, body, 0o600); err != nil {
			return "", err
		}
		copies = append(copies, dst)
	}
	if !found {
		return "", errors.New("no bundletool among the Android plugin's libraries, so the bundle's code cannot be signed (:app:bundletoolClasspath in android/app/build.gradle.kts)")
	}
	return strings.Join(copies, string(os.PathListSeparator)), nil
}
