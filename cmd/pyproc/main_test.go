package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// buildInModule compiles a generated file against this repository's own API.
func buildInModule(t *testing.T, sourcePath string) {
	t.Helper()
	buildCmd := exec.Command("go", "build", "-o", filepath.Join(t.TempDir(), "app"), sourcePath)
	if buildOutput, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("generated code does not compile: %v\n%s", err, buildOutput)
	}
}

func checkPythonSyntax(t *testing.T, scriptPath string) {
	t.Helper()
	parseCmd := exec.Command("python3", "-c", "import ast,sys; ast.parse(open(sys.argv[1]).read())", scriptPath)
	if parseOutput, err := parseCmd.CombinedOutput(); err != nil {
		t.Fatalf("generated Python is invalid: %v\n%s", err, parseOutput)
	}
}

func TestInitGeneratesWorkingProject(t *testing.T) {
	projectDir := filepath.Join(t.TempDir(), "demo")
	rootCmd.SetArgs([]string{"init", projectDir})
	if err := rootCmd.Execute(); err != nil {
		t.Fatal(err)
	}
	for relativePath, expectedPin := range map[string]string{
		"go.mod":                         "require github.com/YuminosukeSato/pyproc v" + version,
		"worker/python/requirements.txt": "pyproc-worker==" + version,
	} {
		manifest, err := os.ReadFile(filepath.Join(projectDir, relativePath))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains("\n"+string(manifest)+"\n", "\n"+expectedPin+"\n") {
			t.Errorf("generated %s missing %q", relativePath, expectedPin)
		}
	}
	for _, relativePath := range []string{"Makefile", "README.md"} {
		if _, err := os.Stat(filepath.Join(projectDir, relativePath)); err != nil {
			t.Errorf("missing %s: %v", relativePath, err)
		}
	}
	buildInModule(t, filepath.Join(projectDir, "cmd", "app", "main.go"))
	checkPythonSyntax(t, filepath.Join(projectDir, "worker", "python", "worker.py"))
}

func TestScaffoldGeneratesWorkingCode(t *testing.T) {
	outputDir := t.TempDir()
	for _, language := range []string{"go", "python"} {
		rootCmd.SetArgs([]string{"scaffold", language, "--name", "demo", "--output", outputDir})
		if err := rootCmd.Execute(); err != nil {
			t.Fatal(err)
		}
	}
	buildInModule(t, filepath.Join(outputDir, "demo_client.go"))
	checkPythonSyntax(t, filepath.Join(outputDir, "demo_worker.py"))
}
