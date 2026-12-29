package main

import (
	"flag"
	"os"
	"path/filepath"
	"testing"
)

func TestFailedGenerationPreservesFiles(t *testing.T) {
	dir := t.TempDir()
	schema := filepath.Join(dir, "schema.tql")
	output := filepath.Join(dir, "models.go")
	for path, content := range map[string]string{schema: "define entity person;", output: "package previous"} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		output, pkg, want string
	}{
		{output, "bad-package", "package previous"},
		{schema, "models", "define entity person;"},
	} {
		fs := flag.NewFlagSet("tqlgen", flag.ContinueOnError)
		if err := run(fs, []string{"-schema", schema, "-out", tc.output, "-pkg", tc.pkg}); err == nil {
			t.Fatalf("expected error for %s, package %s", tc.output, tc.pkg)
		}
		if got, err := os.ReadFile(tc.output); err != nil || string(got) != tc.want {
			t.Fatalf("after failure %s contains %q, err=%v", tc.output, got, err)
		}
	}
}

func TestWriteGeneratedPreservesOutputLink(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "models.go")
	link := filepath.Join(dir, "current.go")
	schema := filepath.Join(dir, "schema.tql")
	for _, name := range []string{path, schema} {
		if err := os.WriteFile(name, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(path, link); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}
	if err := writeGenerated(schema, link, []byte("updated")); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "updated" {
		t.Fatalf("target=%q err=%v", data, err)
	}
	if target, err := os.Readlink(link); err != nil || target != path {
		t.Fatalf("link=%q err=%v", target, err)
	}
}

func TestWriteGeneratedRejectsDanglingLink(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, "current.go")
	target := filepath.Join(dir, "missing.go")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}
	if err := writeGenerated(filepath.Join(dir, "schema.tql"), link, []byte("updated")); err == nil {
		t.Error("expected an error for a dangling output symlink")
	}
	if got, err := os.Readlink(link); err != nil || got != target {
		t.Fatalf("link=%q err=%v", got, err)
	}
}

func TestWriteGeneratedOutputPermissions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "models.go")
	schema := filepath.Join(dir, "schema.tql")
	for _, name := range []string{path, schema} {
		if err := os.WriteFile(name, []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}
	if err := writeGenerated(schema, path, []byte("new")); err == nil {
		t.Error("replaced a read-only file")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "old" {
		t.Fatalf("read-only file contains %q, err=%v", data, err)
	}
	if err := os.Chmod(path, 0o664); err != nil {
		t.Fatal(err)
	}
	if err := writeGenerated(schema, path, []byte("new")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o664 {
		t.Errorf("output mode = %o, want 664", got)
	}
}
