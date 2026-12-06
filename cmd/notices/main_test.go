// SPDX-License-Identifier: MIT
package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestBinaryNoticesExcludeDependenciesNotInExecutable(t *testing.T) {
	directory := t.TempDir()
	source := filepath.Join(directory, "fixture.go")
	if err := os.WriteFile(source, []byte("package main\nimport \"fmt\"\nfunc main() { fmt.Println(\"fixture\") }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(directory, "fixture.exe")
	build := exec.Command("go", "build", "-o", binary, source)
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build fixture: %v: %s", err, output)
	}
	out := filepath.Join(directory, "notices")
	if err := collectBinary(binary, out); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(out, "components.json"))
	if err != nil {
		t.Fatal(err)
	}
	var components []component
	if err := json.Unmarshal(data, &components); err != nil {
		t.Fatal(err)
	}
	if len(components) != 1 || components[0].Module != "Go-standard-library" {
		t.Fatalf("fixture must not inherit Pion or test dependencies: %+v", components)
	}
	if _, err := os.Stat(filepath.Join(out, "BUILD-INFO.json")); err != nil {
		t.Fatal(err)
	}
}
