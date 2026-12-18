package config

import (
	"go/parser"
	"go/token"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
)

func TestConfigUsesDatabaseConfigHelpersWithoutDatabaseDependency(t *testing.T) {
	_, sourceFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve config test source path")
	}
	file, err := parser.ParseFile(token.NewFileSet(), filepath.Join(filepath.Dir(sourceFile), "config.go"), nil, parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	hasSharedHelpers := false
	for _, imported := range file.Imports {
		path, err := strconv.Unquote(imported.Path.Value)
		if err != nil {
			t.Fatal(err)
		}
		if path == "github.com/apimgr/cairnbin/src/database" {
			t.Fatal("config must not import database; shared configuration helpers belong in dbconfig")
		}
		if path == "github.com/apimgr/cairnbin/src/dbconfig" {
			hasSharedHelpers = true
		}
	}
	if !hasSharedHelpers {
		t.Fatal("config must import the lightweight dbconfig helper package")
	}
}
