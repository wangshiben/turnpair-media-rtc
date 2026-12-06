// SPDX-License-Identifier: MIT
package main

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestArchiveUsesPortablePathsAndExecutablePermissions(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "media-rtc-linux-amd64")
	if err := os.MkdirAll(filepath.Join(directory, "licenses"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"media-rtc", "LICENSE", "licenses/dependency.txt"} {
		if err := os.WriteFile(filepath.Join(directory, file), []byte(file), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := writeChecksums(directory); err != nil {
		t.Fatal(err)
	}
	destination := filepath.Join(t.TempDir(), "release.zip")
	if err := writeArchive(destination, directory, "media-rtc"); err != nil {
		t.Fatal(err)
	}
	archive, err := zip.OpenReader(destination)
	if err != nil {
		t.Fatal(err)
	}
	defer archive.Close()
	if len(archive.File) != 4 {
		t.Fatalf("missing binary, notices or checksum list: %d files", len(archive.File))
	}
	for _, file := range archive.File {
		if strings.Contains(file.Name, "\\") || !strings.HasPrefix(file.Name, "media-rtc-linux-amd64/") {
			t.Fatalf("non-portable archive path: %s", file.Name)
		}
		if file.Name == "media-rtc-linux-amd64/media-rtc" && file.Mode().Perm() != 0755 {
			t.Fatalf("Linux executable permission lost: %v", file.Mode())
		}
	}
}
