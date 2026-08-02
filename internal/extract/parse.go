package extract

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// ParsedFile is one source file plus its repo-relative path.
type ParsedFile struct {
	RelPath string
	Syntax  *ast.File
}

// ParsedRepo is every non-vendored, non-test Go file in a repository.
type ParsedRepo struct {
	Name  string
	Root  string
	Fset  *token.FileSet
	Files []*ParsedFile
}

// ParseRepo reads and parses a repository from disk.
//
// Parse errors on individual files are skipped rather than fatal: a manifest built
// from most of a repo is more useful than no manifest, and a file that will not
// parse cannot contribute routes or calls anyway.
func ParseRepo(name, root string) (*ParsedRepo, error) {
	repo := &ParsedRepo{Name: name, Root: root, Fset: token.NewFileSet()}

	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return nil
		}
		if d.IsDir() {
			if isSkippableDir(d.Name()) {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || isSkippablePath(rel) {
			return nil
		}
		src, readErr := os.ReadFile(path)
		if readErr != nil {
			return nil
		}
		syntax, parseErr := parser.ParseFile(repo.Fset, path, src, parser.ParseComments)
		if parseErr != nil {
			return nil
		}
		repo.Files = append(repo.Files, &ParsedFile{RelPath: filepath.ToSlash(rel), Syntax: syntax})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return repo, nil
}

func isSkippableDir(name string) bool {
	switch name {
	case "vendor", "testdata", ".git", "node_modules", ".gitnexus", ".idea":
		return true
	}
	return false
}
