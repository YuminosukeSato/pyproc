// Package main provides the pyproc CLI for scaffolding Python worker projects.
package main

import (
	"bytes"
	"embed"
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"text/template"

	"github.com/spf13/cobra"
)

//go:embed templates/*
var templates embed.FS

// version is the pyproc release this CLI belongs to. Generated projects
// require it, so bump it together with the release tag.
const version = "0.10.0"

var rootCmd = &cobra.Command{
	Use:   "pyproc",
	Short: "PyProc - Call Python from Go without CGO",
	Long: `PyProc is a high-performance IPC library for Go and Python integration.
It uses Unix domain sockets for fast, secure communication between Go and Python processes.`,
	Version: version,
}

var initCmd = &cobra.Command{
	Use:   "init [project-name]",
	Short: "Initialize a new PyProc project",
	Long:  `Creates a new PyProc project with Go and Python scaffolding.`,
	Args:  cobra.MaximumNArgs(1),
	RunE:  runInit,
}

var scaffoldCmd = &cobra.Command{
	Use:   "scaffold [type]",
	Short: "Generate scaffold code",
	Long:  `Generate scaffold code for Go or Python workers.`,
	Args:  cobra.ExactArgs(1),
	RunE:  runScaffold,
}

func init() {
	rootCmd.AddCommand(initCmd)
	rootCmd.AddCommand(scaffoldCmd)

	initCmd.Flags().String("go-module", "", "Go module name (e.g., github.com/user/project)")

	scaffoldCmd.Flags().String("name", "worker", "Name of the worker")
	scaffoldCmd.Flags().String("output", ".", "Output directory")
}

func main() {
	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func runInit(cmd *cobra.Command, args []string) error {
	projectName := "pyproc-app"
	if len(args) > 0 {
		projectName = args[0]
	}

	goModule, _ := cmd.Flags().GetString("go-module")

	if goModule == "" {
		goModule = fmt.Sprintf("github.com/example/%s", filepath.Base(projectName))
	}

	// Create project directory
	if err := os.MkdirAll(projectName, 0755); err != nil {
		return fmt.Errorf("failed to create project directory: %w", err)
	}

	// Generate project structure
	dirs := []string{
		filepath.Join(projectName, "cmd", "app"),
		filepath.Join(projectName, "worker", "python"),
		filepath.Join(projectName, "api"),
	}

	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return fmt.Errorf("failed to create directory %s: %w", dir, err)
		}
	}

	// Template data
	data := struct {
		ProjectName string
		GoModule    string
		Version     string
	}{
		ProjectName: filepath.Base(projectName),
		GoModule:    goModule,
		Version:     version,
	}

	// Generate files from templates
	files := map[string]string{
		"templates/go.mod.tmpl":           filepath.Join(projectName, "go.mod"),
		"templates/main.go.tmpl":          filepath.Join(projectName, "cmd", "app", "main.go"),
		"templates/worker.py.tmpl":        filepath.Join(projectName, "worker", "python", "worker.py"),
		"templates/requirements.txt.tmpl": filepath.Join(projectName, "worker", "python", "requirements.txt"),
		"templates/README.md.tmpl":        filepath.Join(projectName, "README.md"),
		"templates/Makefile.tmpl":         filepath.Join(projectName, "Makefile"),
	}

	for tmplPath, outPath := range files {
		if err := generateFromTemplate(tmplPath, outPath, data); err != nil {
			return fmt.Errorf("failed to generate %s: %w", outPath, err)
		}
	}

	fmt.Printf("✅ Created PyProc project: %s\n", projectName)
	fmt.Printf("\nNext steps:\n")
	fmt.Printf("  cd %s\n", projectName)
	fmt.Printf("  go mod tidy\n")
	fmt.Printf("  pip install -r worker/python/requirements.txt\n")
	fmt.Printf("  make run\n")

	return nil
}

func runScaffold(cmd *cobra.Command, args []string) error {
	scaffoldType := args[0]
	name, _ := cmd.Flags().GetString("name")
	output, _ := cmd.Flags().GetString("output")

	data := struct {
		Name string
	}{
		Name: name,
	}

	switch scaffoldType {
	case "go", "golang":
		outPath := filepath.Join(output, fmt.Sprintf("%s_client.go", name))
		return generateFromTemplate("templates/scaffold_go.tmpl", outPath, data)

	case "python", "py":
		outPath := filepath.Join(output, fmt.Sprintf("%s_worker.py", name))
		return generateFromTemplate("templates/scaffold_python.tmpl", outPath, data)

	default:
		return fmt.Errorf("unknown scaffold type: %s (use 'go' or 'python')", scaffoldType)
	}
}

func generateFromTemplate(tmplPath, outPath string, data interface{}) error {
	// Read template from embedded files
	tmplContent, err := templates.ReadFile(tmplPath)
	if err != nil {
		return fmt.Errorf("failed to read template: %w", err)
	}

	// Parse and execute template
	tmpl, err := template.New(filepath.Base(tmplPath)).Parse(string(tmplContent))
	if err != nil {
		return fmt.Errorf("failed to parse template: %w", err)
	}

	// Execute template
	var out bytes.Buffer
	if err := tmpl.Execute(&out, data); err != nil {
		return fmt.Errorf("failed to execute template: %w", err)
	}
	content := out.Bytes()
	if filepath.Ext(outPath) == ".go" {
		if content, err = format.Source(content); err != nil {
			return fmt.Errorf("failed to format generated code: %w", err)
		}
	}

	if err := os.WriteFile(outPath, content, 0644); err != nil {
		return fmt.Errorf("failed to write output file: %w", err)
	}

	fmt.Printf("Generated: %s\n", outPath)
	return nil
}
