// SPDX-License-Identifier: MIT
// 统计实际编入中继程序的模块，排除仅供测试使用的依赖。
package main

import (
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

type module struct {
	Path, Version, Dir string
	Main               bool
	Replace            *module
}
type compiledPackage struct{ Module *module }
type attachment struct{ File, SHA256 string }
type component struct {
	Module, Version string
	Notices         []attachment
}

func collect() error {
	out := flag.String("out", "licenses", "notice output directory")
	binary := flag.String("binary", "", "read the exact dependency set from a built executable")
	flag.Parse()
	if *binary != "" {
		return collectBinary(*binary, *out)
	}
	cmd := exec.Command("go", "list", "-deps", "-json", ".")
	data, err := cmd.Output()
	if err != nil {
		return err
	}
	modules := map[string]*module{}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	for {
		var pkg compiledPackage
		err := decoder.Decode(&pkg)
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if pkg.Module != nil && !pkg.Module.Main {
			modules[pkg.Module.Path] = pkg.Module
		}
	}
	goroot, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		return err
	}
	version, err := exec.Command("go", "version").Output()
	if err != nil {
		return err
	}
	modules["Go-standard-library"] = &module{Path: "Go-standard-library", Version: strings.TrimSpace(string(version)), Dir: strings.TrimSpace(string(goroot))}
	return writeNotices(*out, modules)
}

// 发布包使用二进制的 build info，而不是当前主机 go list -deps 的结果。
// 交叉编译与测试依赖不会因此被误记到成品的模块清单中。
func collectBinary(binary, out string) error {
	info, err := buildinfo.ReadFile(binary)
	if err != nil {
		return err
	}
	data, err := exec.Command("go", "list", "-m", "-json", "all").Output()
	if err != nil {
		return err
	}
	available := map[string]*module{}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	for {
		var m module
		if err := decoder.Decode(&m); err == io.EOF {
			break
		} else if err != nil {
			return err
		}
		available[m.Path] = &m
	}
	modules := map[string]*module{}
	for _, dependency := range info.Deps {
		m := available[dependency.Path]
		if dependency.Replace != nil || m == nil || m.Replace != nil || m.Version != dependency.Version || m.Dir == "" {
			return fmt.Errorf("binary dependency does not match available module source: %s@%s", dependency.Path, dependency.Version)
		}
		modules[m.Path] = m
	}
	version, err := exec.Command("go", "env", "GOVERSION").Output()
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(version)) != info.GoVersion {
		return fmt.Errorf("binary uses %s; collect its toolchain notices with that Go version", info.GoVersion)
	}
	goroot, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		return err
	}
	modules["Go-standard-library"] = &module{Path: "Go-standard-library", Version: info.GoVersion, Dir: strings.TrimSpace(string(goroot))}
	if err := writeNotices(out, modules); err != nil {
		return err
	}
	data, err = json.MarshalIndent(info, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(out, "BUILD-INFO.json"), append(data, '\n'), 0644)
}

func writeNotices(out string, modules map[string]*module) error {
	paths := make([]string, 0, len(modules))
	for path := range modules {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	if err := os.MkdirAll(out, 0755); err != nil {
		return err
	}
	var components []component
	for _, path := range paths {
		m := modules[path]
		entries, err := os.ReadDir(m.Dir)
		if err != nil {
			return err
		}
		c := component{Module: m.Path, Version: m.Version}
		for _, entry := range entries {
			name := strings.ToUpper(entry.Name())
			if entry.IsDir() || !(name == "LICENSE" || strings.HasPrefix(name, "LICENSE.") || name == "COPYING" || name == "NOTICE" || name == "PATENTS" || name == "COPYRIGHT") {
				continue
			}
			data, err := os.ReadFile(filepath.Join(m.Dir, entry.Name()))
			if err != nil {
				return err
			}
			dest := strings.ReplaceAll(m.Path, "/", "__") + "__" + entry.Name() + ".txt"
			if err := os.WriteFile(filepath.Join(out, dest), data, 0644); err != nil {
				return err
			}
			hash := sha256.Sum256(data)
			c.Notices = append(c.Notices, attachment{File: dest, SHA256: hex.EncodeToString(hash[:])})
		}
		if len(c.Notices) == 0 {
			return errors.New("module has no root license evidence: " + m.Path)
		}
		components = append(components, c)
	}
	data, err := json.MarshalIndent(components, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(out, "components.json"), append(data, '\n'), 0644); err != nil {
		return err
	}
	fmt.Printf("Recorded notices for %d compiled modules/toolchain components\n", len(components))
	return nil
}
func main() {
	if err := collect(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
