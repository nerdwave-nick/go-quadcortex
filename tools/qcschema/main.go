// Command qcschema recovers the protobuf schemas embedded in a program, such
// as the Cortex Control application, for generating a go-quadcortex module.
//
// Programs built with the full C++ (or Go) protobuf runtime embed each
// .proto file as a serialized FileDescriptorProto. qcschema finds those,
// rebuilds them into descriptors, and writes:
//
//   - descriptors.binpb: a FileDescriptorSet, ready for
//     protoc --descriptor_set_in=descriptors.binpb
//   - one readable .proto file per recovered schema
//
// Usage:
//
//	qcschema [-o DIR] [-all] PATH...
//
// A PATH may be a directory, such as an application's install folder; every
// regular file under it is scanned.
//
// By default the protobuf runtime's own google/protobuf/* files are left out
// of the .proto output (they stay in the descriptor set when imported).
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"google.golang.org/protobuf/proto"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "qcschema: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	outDir := flag.String("o", "qcschema-out", "output directory")
	all := flag.Bool("all", false, "also write the protobuf runtime's google/protobuf/* schemas as .proto files")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "usage: %s [-o DIR] [-all] PATH...\n\nA PATH may be a file or a directory to scan recursively.\n\nflags:\n", os.Args[0])
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() == 0 {
		flag.Usage()
		return errors.New("no input files")
	}

	paths, err := inputFiles(flag.Args())
	if err != nil {
		return err
	}
	var results []Result
	var unresolved []Unresolved
	seen := map[string]bool{}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		found, missing := Scan(data)
		if len(found) == 0 && len(missing) == 0 && len(paths) > 1 {
			continue // keep directory scans readable
		}
		fmt.Printf("%s: %d schema files recovered, %d unresolved\n", path, len(found), len(missing))
		for _, r := range found {
			if !seen[r.Proto.GetName()] {
				seen[r.Proto.GetName()] = true
				results = append(results, r)
			}
		}
		unresolved = append(unresolved, missing...)
	}
	if len(results) == 0 {
		return errors.New("no embedded schemas found; the program may use the protobuf lite runtime")
	}

	if err := os.MkdirAll(*outDir, 0o755); err != nil {
		return err
	}
	set := DescriptorSet(results)
	raw, err := proto.MarshalOptions{Deterministic: true}.Marshal(set)
	if err != nil {
		return err
	}
	setPath := filepath.Join(*outDir, "descriptors.binpb")
	if err := os.WriteFile(setPath, raw, 0o644); err != nil {
		return err
	}
	fmt.Printf("wrote %s (%d files)\n", setPath, len(set.File))

	for _, r := range results {
		name := r.Proto.GetName()
		if !*all && strings.HasPrefix(name, "google/protobuf/") {
			continue
		}
		out := filepath.Join(*outDir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(out, []byte(Print(r.File)), 0o644); err != nil {
			return err
		}
		messages, enums := messageCount(r.File)
		fmt.Printf("  %-50s package %-28q %4d messages %4d enums  (offset 0x%x)\n", name, r.File.Package(), messages, enums, r.Offset)
	}
	for _, u := range unresolved {
		fmt.Printf("  unresolved %s at 0x%x: %v\n", u.Name, u.Offset, u.Err)
	}
	return nil
}

// inputFiles expands directories into the regular files beneath them.
func inputFiles(args []string) ([]string, error) {
	var files []string
	for _, arg := range args {
		info, err := os.Stat(arg)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			files = append(files, arg)
			continue
		}
		err = filepath.WalkDir(arg, func(path string, entry os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.Type().IsRegular() {
				files = append(files, path)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return files, nil
}
