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
const version = "0.8.0"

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
	projectDir := "pyproc-app"
	if len(args) > 0 {
		projectDir = args[0]
	}

	goModule, _ := cmd.Flags().GetString("go-module")

	if goModule == "" {
		goModule = fmt.Sprintf("github.com/example/%s", filepath.Base(projectDir))
	}

	// Create project directory
	if err := os.MkdirAll(projectDir, 0755); err != nil {
		return fmt.Errorf("failed to create project directory: %w", err)
	}

	// Generate project structure
	projectDirs := []string{
		filepath.Join(projectDir, "cmd", "app"),
		filepath.Join(projectDir, "worker", "python"),
		filepath.Join(projectDir, "api"),
	}

	for _, subdir := range projectDirs {
		if err := os.MkdirAll(subdir, 0755); err != nil {
			return fmt.Errorf("failed to create directory %s: %w", subdir, err)
		}
	}

	// Template data
	templateData := struct {
		ProjectName string
		GoModule    string
		Version     string
	}{
		ProjectName: filepath.Base(projectDir),
		GoModule:    goModule,
		Version:     version,
	}

	// Generate files from templates
	templateOutputs := map[string]string{
		"templates/go.mod.tmpl":           filepath.Join(projectDir, "go.mod"),
		"templates/main.go.tmpl":          filepath.Join(projectDir, "cmd", "app", "main.go"),
		"templates/worker.py.tmpl":        filepath.Join(projectDir, "worker", "python", "worker.py"),
		"templates/requirements.txt.tmpl": filepath.Join(projectDir, "worker", "python", "requirements.txt"),
		"templates/README.md.tmpl":        filepath.Join(projectDir, "README.md"),
		"templates/Makefile.tmpl":         filepath.Join(projectDir, "Makefile"),
	}

	for templatePath, outputPath := range templateOutputs {
		if err := renderProjectFile(templatePath, outputPath, templateData); err != nil {
			return fmt.Errorf("failed to generate %s: %w", outputPath, err)
		}
	}

	fmt.Printf("✅ Created PyProc project: %s\n", projectDir)
	fmt.Printf("\nNext steps:\n")
	fmt.Printf("  cd %s\n", projectDir)
	fmt.Printf("  go mod tidy\n")
	fmt.Printf("  pip install -r worker/python/requirements.txt\n")
	fmt.Printf("  make run\n")

	return nil
}

func runScaffold(cmd *cobra.Command, args []string) error {
	scaffoldType := args[0]
	workerName, _ := cmd.Flags().GetString("name")
	outputDir, _ := cmd.Flags().GetString("output")

	templateData := struct {
		Name string
	}{
		Name: workerName,
	}

	switch scaffoldType {
	case "go", "golang":
		outputPath := filepath.Join(outputDir, fmt.Sprintf("%s_client.go", workerName))
		return renderProjectFile("templates/scaffold_go.tmpl", outputPath, templateData)

	case "python", "py":
		outputPath := filepath.Join(outputDir, fmt.Sprintf("%s_worker.py", workerName))
		return renderProjectFile("templates/scaffold_python.tmpl", outputPath, templateData)

	default:
		return fmt.Errorf("unknown scaffold type: %s (use 'go' or 'python')", scaffoldType)
	}
}

func renderProjectFile(templatePath, outputPath string, templateData interface{}) error {
	// Read template from embedded files
	templateSource, err := templates.ReadFile(templatePath)
	if err != nil {
		return fmt.Errorf("failed to read template: %w", err)
	}

	// Parse and execute template
	fileTemplate, err := template.New(filepath.Base(templatePath)).Parse(string(templateSource))
	if err != nil {
		return fmt.Errorf("failed to parse template: %w", err)
	}

	// Execute template
	var renderedTemplate bytes.Buffer
	if err := fileTemplate.Execute(&renderedTemplate, templateData); err != nil {
		return fmt.Errorf("failed to execute template: %w", err)
	}
	generatedSource := renderedTemplate.Bytes()
	if filepath.Ext(outputPath) == ".go" {
		if generatedSource, err = format.Source(generatedSource); err != nil {
			return fmt.Errorf("failed to format generated code: %w", err)
		}
	}

	if err := os.WriteFile(outputPath, generatedSource, 0644); err != nil {
		return fmt.Errorf("failed to write output file: %w", err)
	}

	fmt.Printf("Generated: %s\n", outputPath)
	return nil
}
