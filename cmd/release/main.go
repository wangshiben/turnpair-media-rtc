// SPDX-License-Identifier: MIT
// 构建可独立传递的中继 ZIP，将目标二进制、对应声明和校验清单放在一起。
package main

import (
	"archive/zip"
	"crypto/sha256"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func run() error {
	goos := flag.String("goos", runtime.GOOS, "target OS: linux or windows")
	goarch := flag.String("goarch", "amd64", "target architecture: amd64 or arm64")
	out := flag.String("out", ".local/releases", "archive output directory")
	flag.Parse()
	if (*goos != "linux" && *goos != "windows") || (*goarch != "amd64" && *goarch != "arm64") {
		return fmt.Errorf("unsupported target %s/%s", *goos, *goarch)
	}
	if err := os.MkdirAll(*out, 0755); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(*out, ".rtc-release-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	name := "media-rtc-" + *goos + "-" + *goarch
	content := filepath.Join(stage, name)
	if err := os.Mkdir(content, 0755); err != nil {
		return err
	}
	binaryName := "media-rtc"
	if *goos == "windows" {
		binaryName += ".exe"
	}
	binary := filepath.Join(content, binaryName)
	build := exec.Command("go", "build", "-trimpath", "-ldflags=-s -w", "-o", binary, ".")
	build.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+*goos, "GOARCH="+*goarch)
	build.Stdout, build.Stderr = os.Stdout, os.Stderr
	if err := build.Run(); err != nil {
		return fmt.Errorf("build relay: %w", err)
	}
	notices := exec.Command("go", "run", "./cmd/notices", "-binary", binary, "-out", filepath.Join(content, "licenses"))
	notices.Stdout, notices.Stderr = os.Stdout, os.Stderr
	if err := notices.Run(); err != nil {
		return fmt.Errorf("collect binary notices: %w", err)
	}
	for _, file := range []string{"LICENSE", "LICENSE_SCOPE.md", "NOTICE", "THIRD_PARTY.md", "README.md", "go.mod", "go.sum"} {
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(content, file), data, 0644); err != nil {
			return err
		}
	}
	if err := writeChecksums(content); err != nil {
		return err
	}
	archive := filepath.Join(stage, name+".zip")
	if err := writeArchive(archive, content, binaryName); err != nil {
		return err
	}
	destination := filepath.Join(*out, name+".zip")
	if err := os.Rename(archive, destination); err != nil {
		return err
	}
	fmt.Println(destination)
	return nil
}

func writeChecksums(directory string) error {
	var sums strings.Builder
	err := filepath.WalkDir(directory, func(file string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(directory, file)
		if err != nil {
			return err
		}
		fmt.Fprintf(&sums, "%x  %s\n", sha256.Sum256(data), filepath.ToSlash(relative))
		return nil
	})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(directory, "SHA256SUMS"), []byte(sums.String()), 0644)
}

func writeArchive(destination, directory, binaryName string) (result error) {
	file, err := os.Create(destination)
	if err != nil {
		return err
	}
	defer func() {
		if err := file.Close(); result == nil {
			result = err
		}
	}()
	archive := zip.NewWriter(file)
	defer func() {
		if err := archive.Close(); result == nil {
			result = err
		}
	}()
	return filepath.WalkDir(directory, func(file string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		relative, err := filepath.Rel(directory, file)
		if err != nil {
			return err
		}
		header := &zip.FileHeader{Name: filepath.ToSlash(filepath.Join(filepath.Base(directory), relative)), Method: zip.Deflate}
		header.SetMode(0644)
		if relative == binaryName {
			header.SetMode(0755)
		}
		writer, err := archive.CreateHeader(header)
		if err != nil {
			return err
		}
		source, err := os.Open(file)
		if err != nil {
			return err
		}
		defer source.Close()
		_, err = io.Copy(writer, source)
		return err
	})
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
