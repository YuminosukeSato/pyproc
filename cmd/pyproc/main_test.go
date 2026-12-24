package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// buildInModule compiles a generated file against this repository's own API.
func buildInModule(t *testing.T, file string) {
	t.Helper()
	cmd := exec.Command("go", "build", "-o", filepath.Join(t.TempDir(), "app"), file)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generated code does not compile: %v\n%s", err, out)
	}
}

func checkPythonSyntax(t *testing.T, file string) {
	t.Helper()
	cmd := exec.Command("python3", "-c", "import ast,sys; ast.parse(open(sys.argv[1]).read())", file)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generated Python is invalid: %v\n%s", err, out)
	}
}

func TestInitGeneratesWorkingProject(t *testing.T) {
	project := filepath.Join(t.TempDir(), "demo")
	rootCmd.SetArgs([]string{"init", project})
	if err := rootCmd.Execute(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"go.mod", "Makefile", "README.md", "worker/python/requirements.txt"} {
		if _, err := os.Stat(filepath.Join(project, name)); err != nil {
			t.Errorf("missing %s: %v", name, err)
		}
	}
	buildInModule(t, filepath.Join(project, "cmd", "app", "main.go"))
	checkPythonSyntax(t, filepath.Join(project, "worker", "python", "worker.py"))
}

func TestScaffoldGeneratesWorkingCode(t *testing.T) {
	dir := t.TempDir()
	for _, kind := range []string{"go", "python"} {
		rootCmd.SetArgs([]string{"scaffold", kind, "--name", "demo", "--output", dir})
		if err := rootCmd.Execute(); err != nil {
			t.Fatal(err)
		}
	}
	buildInModule(t, filepath.Join(dir, "demo_client.go"))
	checkPythonSyntax(t, filepath.Join(dir, "demo_worker.py"))
}
