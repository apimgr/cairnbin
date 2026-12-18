// Command apisnapshot writes canonical API specification candidates.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/apimgr/cairnbin/src/graphql"
	"github.com/apimgr/cairnbin/src/swagger"
)

func main() {
	out := flag.String("output", "", "temporary generated-api candidate directory")
	flag.Parse()
	if err := generate(*out); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func generate(output string) error {
	root, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("resolve project directory: %w", err)
	}
	projectTmp := os.Getenv("PROJECT_TMP_DIR")
	if projectTmp == "" {
		return fmt.Errorf("PROJECT_TMP_DIR must identify the stable project temp root")
	}
	projectTmp, err = filepath.Abs(projectTmp)
	if err != nil {
		return fmt.Errorf("resolve PROJECT_TMP_DIR: %w", err)
	}
	if output == "" {
		return fmt.Errorf("-output must name a generated-api directory beneath PROJECT_TMP_DIR/runs")
	}
	output, err = filepath.Abs(output)
	if err != nil {
		return fmt.Errorf("resolve candidate directory: %w", err)
	}
	relative, err := filepath.Rel(projectTmp, output)
	if err != nil || relative == "." || relative == ".." || filepath.IsAbs(relative) || !hasGeneratedAPISuffix(relative) {
		return fmt.Errorf("candidate directory %q must be under PROJECT_TMP_DIR/runs/{run-id}/generated-api", output)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		return fmt.Errorf("run from project root: %w", err)
	}
	if err := os.MkdirAll(output, 0o700); err != nil {
		return fmt.Errorf("create candidate directory: %w", err)
	}
	openapi, err := swagger.SnapshotJSON("Cairnbin API", "devel", "v1")
	if err != nil {
		return fmt.Errorf("generate OpenAPI snapshot: %w", err)
	}
	if err := os.WriteFile(filepath.Join(output, "openapi.json"), append(openapi, '\n'), 0o600); err != nil {
		return fmt.Errorf("write OpenAPI candidate: %w", err)
	}
	if err := os.WriteFile(filepath.Join(output, "schema.graphql"), graphql.SnapshotSDL(), 0o600); err != nil {
		return fmt.Errorf("write GraphQL candidate: %w", err)
	}
	return nil
}

func hasGeneratedAPISuffix(path string) bool {
	parts := strings.Split(filepath.ToSlash(filepath.Clean(path)), "/")
	return len(parts) >= 3 && parts[0] == "runs" && parts[len(parts)-1] == "generated-api" && filepath.IsLocal(path)
}
