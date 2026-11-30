//go:build !unix

package main

// dirWritableQuiet is dirWritable where access(2) is not: Windows answers
// with ACLs no permission bit shows. Doctor's client.update row never reaches
// it there, since a Windows client does not follow its server by itself
// (followOff).
func dirWritableQuiet(dir string) bool {
	return dirWritable(dir)
}
