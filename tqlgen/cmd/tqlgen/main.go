// tqlgen generates Go code from TypeQL schema files.
//
// Usage:
//
//	tqlgen -schema schema.tql [-out models_gen.go] [-pkg models] [-acronyms]
//	tqlgen -schema schema.tql -registry [-out registry_gen.go] [-pkg graph]
package main

import (
	"bytes"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/CaliLuke/go-typeql/v3/tqlgen"
)

const version = "0.4.0"

func main() {
	if err := run(flag.CommandLine, os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func run(fs *flag.FlagSet, args []string) error {
	schemaFile := fs.String("schema", "", "Path to TypeQL schema file (required)")
	outFile := fs.String("out", "", "Output Go file (default: stdout)")
	pkg := fs.String("pkg", "models", "Package name for generated code")
	acronyms := fs.Bool("acronyms", true, "Apply Go naming conventions for acronyms (ID, URL, etc.)")
	skipAbstract := fs.Bool("skip-abstract", true, "Skip abstract types in output")
	inherit := fs.Bool("inherit", true, "Accumulate inherited owns from parent types")
	showVersion := fs.Bool("version", false, "Print version and exit")
	enums := fs.Bool("enums", true, "Generate string constants from @values constraints")
	versionStr := fs.String("schema-version", "", "Schema version string (included in generated header)")
	registry := fs.Bool("registry", false, "Generate schema registry instead of Go structs")
	dto := fs.Bool("dto", false, "Generate DTO structs (Out/Create/Patch) for HTTP APIs")
	idField := fs.String("id-field", "ID", "ID field name in Out DTOs (default: ID)")
	strictOut := fs.Bool("strict-out", false, "Make required fields non-pointer in Out structs")
	skipRelOut := fs.Bool("skip-relation-out", false, "Skip generating relation Out structs")
	typedConsts := fs.Bool("typed-constants", false, "Generate typed string constants (EntityType, RelationType)")
	jsonSchema := fs.Bool("json-schema", false, "Generate JSON schema fragment maps for OpenAPI/LLM use")

	if err := fs.Parse(args); err != nil {
		return err
	}
	if *showVersion {
		fmt.Printf("tqlgen %s\n", version)
		return nil
	}
	if *schemaFile == "" {
		fs.Usage()
		return errors.New("-schema flag is required")
	}

	source, err := os.ReadFile(*schemaFile)
	if err != nil {
		return err
	}
	schemaText := string(source)
	schema, err := tqlgen.ParseSchema(schemaText)
	if err != nil {
		return err
	}
	if *inherit {
		if err := schema.AccumulateInheritance(); err != nil {
			return err
		}
	}

	// A renderer can write invalid Go before it returns a formatting error.
	// Keep the previous output until generation succeeds.
	var out bytes.Buffer
	switch {
	case *dto:
		dtoCfg := tqlgen.DTOConfig{
			PackageName:     *pkg,
			UseAcronyms:     *acronyms,
			SkipAbstract:    *skipAbstract,
			IDFieldName:     *idField,
			StrictOut:       *strictOut,
			SkipRelationOut: *skipRelOut,
		}
		err = tqlgen.RenderDTO(&out, tqlgen.BuildDTOData(schema, dtoCfg))
	case *registry:
		regCfg := tqlgen.RegistryConfig{
			PackageName:    *pkg,
			UseAcronyms:    *acronyms,
			SkipAbstract:   *skipAbstract,
			Enums:          *enums,
			SchemaText:     schemaText,
			SchemaVersion:  *versionStr,
			TypedConstants: *typedConsts,
			JSONSchema:     *jsonSchema,
		}
		err = tqlgen.RenderRegistry(&out, tqlgen.BuildRegistryData(schema, regCfg))
	default:
		cfg := tqlgen.RenderConfig{
			PackageName:   *pkg,
			UseAcronyms:   *acronyms,
			SkipAbstract:  *skipAbstract,
			SchemaVersion: *versionStr,
			Enums:         *enums,
		}
		err = tqlgen.Render(&out, schema, cfg)
	}
	if err != nil {
		return err
	}
	if *outFile == "" {
		_, err = out.WriteTo(os.Stdout)
		return err
	}
	return writeGenerated(*schemaFile, *outFile, out.Bytes())
}

// Write in the destination directory so a failed write leaves the previous file intact.
func writeGenerated(schemaFile, path string, data []byte) error {
	mode := os.FileMode(0o666)
	replace := false
	if dst, err := os.Stat(path); err == nil {
		src, err := os.Stat(schemaFile)
		if err != nil {
			return err
		}
		if os.SameFile(src, dst) {
			return errors.New("-out and -schema refer to the same file")
		}
		if !dst.Mode().IsRegular() {
			return fmt.Errorf("output %q must be a regular file", path)
		}
		mode = dst.Mode().Perm()
		if err := checkWritable(path, mode); err != nil {
			return err
		}
		replace = true
		path, err = filepath.EvalSymlinks(path)
		if err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	} else if _, linkErr := os.Lstat(path); !errors.Is(linkErr, os.ErrNotExist) {
		// Rename would replace a dangling symlink instead of its target.
		return fmt.Errorf("cannot resolve output %q: %w", path, err)
	}

	tmp := filepath.Join(filepath.Dir(path), ".tqlgen-"+rand.Text())
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(data)
	if writeErr == nil && replace {
		// The umask applies to new files only. Keep existing permissions.
		writeErr = f.Chmod(mode)
	}
	closeErr := f.Close()
	err = errors.Join(writeErr, closeErr)
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		return errors.Join(err, os.Remove(tmp))
	}
	return nil
}

// Rename checks directory permissions only. Check the file without truncation.
func checkWritable(path string, mode os.FileMode) error {
	if mode&0o222 == 0 {
		return &os.PathError{Op: "open", Path: path, Err: os.ErrPermission}
	}
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	return f.Close()
}
