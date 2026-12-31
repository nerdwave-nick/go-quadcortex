package main

import (
	"fmt"
	"strconv"
	"strings"

	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
)

// Print renders a recovered file as .proto source. Type references are fully
// qualified (".pkg.Type") so the output compiles without guessing scopes.
// Options other than the ones that change wire behavior or generated types
// (packed, default, map_entry, allow_alias, deprecated) are omitted.
func Print(file protoreflect.FileDescriptor) string {
	p := &printer{}
	p.line("// Code recovered by qcschema from an embedded descriptor. DO NOT EDIT.")
	p.line("// source: %s", file.Path())
	p.blank()
	switch file.Syntax() {
	case protoreflect.Proto3:
		p.line(`syntax = "proto3";`)
	case protoreflect.Editions:
		p.line(`edition = "%s";`, strings.TrimPrefix(protodesc.ToFileDescriptorProto(file).GetEdition().String(), "EDITION_"))
	default:
		p.line(`syntax = "proto2";`)
	}
	if file.Package() != "" {
		p.blank()
		p.line("package %s;", file.Package())
	}
	if imports := file.Imports(); imports.Len() > 0 {
		p.blank()
		for i := 0; i < imports.Len(); i++ {
			imp := imports.Get(i)
			switch {
			case imp.IsPublic:
				p.line(`import public "%s";`, imp.Path())
			case imp.IsWeak:
				p.line(`import weak "%s";`, imp.Path())
			default:
				p.line(`import "%s";`, imp.Path())
			}
		}
	}
	for i := 0; i < file.Enums().Len(); i++ {
		p.blank()
		p.enum(file.Enums().Get(i))
	}
	for i := 0; i < file.Messages().Len(); i++ {
		p.blank()
		p.message(file.Messages().Get(i))
	}
	for i := 0; i < file.Extensions().Len(); i++ {
		p.blank()
		ext := file.Extensions().Get(i)
		p.line("extend %s {", typeRef(ext.ContainingMessage()))
		p.indent++
		p.field(ext, file.Syntax())
		p.indent--
		p.line("}")
	}
	for i := 0; i < file.Services().Len(); i++ {
		p.blank()
		p.service(file.Services().Get(i))
	}
	return p.String()
}

type printer struct {
	strings.Builder
	indent int
}

func (p *printer) line(format string, args ...any) {
	p.WriteString(strings.Repeat("  ", p.indent))
	fmt.Fprintf(p, format, args...)
	p.WriteByte('\n')
}

func (p *printer) blank() { p.WriteByte('\n') }

func typeRef(d protoreflect.Descriptor) string { return "." + string(d.FullName()) }

func (p *printer) enum(e protoreflect.EnumDescriptor) {
	p.line("enum %s {", e.Name())
	p.indent++
	if opts, ok := e.Options().(*descriptorpb.EnumOptions); ok && opts != nil && opts.GetAllowAlias() {
		p.line("option allow_alias = true;")
	}
	for i := 0; i < e.Values().Len(); i++ {
		v := e.Values().Get(i)
		p.line("%s = %d;", v.Name(), v.Number())
	}
	p.reserved(e.ReservedRanges().Len(), func(i int) (int64, int64) {
		r := e.ReservedRanges().Get(i)
		return int64(r[0]), int64(r[1])
	}, e.ReservedNames(), false)
	p.indent--
	p.line("}")
}

func (p *printer) message(m protoreflect.MessageDescriptor) {
	p.line("message %s {", m.Name())
	p.indent++
	for i := 0; i < m.Enums().Len(); i++ {
		p.enum(m.Enums().Get(i))
	}
	for i := 0; i < m.Messages().Len(); i++ {
		if nested := m.Messages().Get(i); !nested.IsMapEntry() {
			p.message(nested)
		}
	}
	printedOneofs := map[protoreflect.FullName]bool{}
	for i := 0; i < m.Fields().Len(); i++ {
		f := m.Fields().Get(i)
		if oneof := f.ContainingOneof(); oneof != nil && !oneof.IsSynthetic() {
			if printedOneofs[oneof.FullName()] {
				continue
			}
			printedOneofs[oneof.FullName()] = true
			p.line("oneof %s {", oneof.Name())
			p.indent++
			for j := 0; j < oneof.Fields().Len(); j++ {
				p.field(oneof.Fields().Get(j), m.ParentFile().Syntax())
			}
			p.indent--
			p.line("}")
			continue
		}
		p.field(f, m.ParentFile().Syntax())
	}
	for i := 0; i < m.ExtensionRanges().Len(); i++ {
		r := m.ExtensionRanges().Get(i)
		p.line("extensions %s;", rangeText(int64(r[0]), int64(r[1]), true))
	}
	for i := 0; i < m.Extensions().Len(); i++ {
		ext := m.Extensions().Get(i)
		p.line("extend %s {", typeRef(ext.ContainingMessage()))
		p.indent++
		p.field(ext, m.ParentFile().Syntax())
		p.indent--
		p.line("}")
	}
	p.reserved(m.ReservedRanges().Len(), func(i int) (int64, int64) {
		r := m.ReservedRanges().Get(i)
		return int64(r[0]), int64(r[1])
	}, m.ReservedNames(), true)
	p.indent--
	p.line("}")
}

// reserved prints reserved ranges and names. Message ranges are end-exclusive
// in descriptors; enum ranges are inclusive.
func (p *printer) reserved(n int, get func(int) (int64, int64), names protoreflect.Names, exclusive bool) {
	if n > 0 {
		parts := make([]string, n)
		for i := 0; i < n; i++ {
			start, end := get(i)
			parts[i] = rangeText(start, end, exclusive)
		}
		p.line("reserved %s;", strings.Join(parts, ", "))
	}
	if names.Len() > 0 {
		parts := make([]string, names.Len())
		for i := 0; i < names.Len(); i++ {
			parts[i] = strconv.Quote(string(names.Get(i)))
		}
		p.line("reserved %s;", strings.Join(parts, ", "))
	}
}

func rangeText(start, end int64, exclusive bool) string {
	if exclusive {
		end--
	}
	switch {
	case start == end:
		return strconv.FormatInt(start, 10)
	case exclusive && end == 536870911, !exclusive && end == 2147483647:
		return fmt.Sprintf("%d to max", start)
	}
	return fmt.Sprintf("%d to %d", start, end)
}

func (p *printer) field(f protoreflect.FieldDescriptor, syntax protoreflect.Syntax) {
	var opts []string
	if fo, ok := f.Options().(*descriptorpb.FieldOptions); ok && fo != nil {
		if fo.Packed != nil {
			opts = append(opts, "packed = "+strconv.FormatBool(fo.GetPacked()))
		}
		if fo.GetDeprecated() {
			opts = append(opts, "deprecated = true")
		}
	}
	if f.HasDefault() && syntax == protoreflect.Proto2 {
		opts = append(opts, "default = "+defaultText(f))
	}
	suffix := ""
	if len(opts) > 0 {
		suffix = " [" + strings.Join(opts, ", ") + "]"
	}

	if f.IsMap() {
		p.line("map<%s, %s> %s = %d%s;", fieldType(f.MapKey()), fieldType(f.MapValue()), f.Name(), f.Number(), suffix)
		return
	}
	label := ""
	switch {
	case f.Cardinality() == protoreflect.Repeated:
		label = "repeated "
	case f.ContainingOneof() != nil && !f.ContainingOneof().IsSynthetic():
		label = ""
	case syntax == protoreflect.Proto2 && f.Cardinality() == protoreflect.Required:
		label = "required "
	case syntax == protoreflect.Proto2:
		label = "optional "
	case f.HasOptionalKeyword():
		label = "optional "
	}
	if f.Kind() == protoreflect.GroupKind {
		// Groups only exist in proto2; print the group body inline.
		p.line("%sgroup %s = %d%s {", label, f.Message().Name(), f.Number(), suffix)
		p.indent++
		for i := 0; i < f.Message().Fields().Len(); i++ {
			p.field(f.Message().Fields().Get(i), syntax)
		}
		p.indent--
		p.line("}")
		return
	}
	p.line("%s%s %s = %d%s;", label, fieldType(f), f.Name(), f.Number(), suffix)
}

func fieldType(f protoreflect.FieldDescriptor) string {
	switch f.Kind() {
	case protoreflect.MessageKind, protoreflect.GroupKind:
		return typeRef(f.Message())
	case protoreflect.EnumKind:
		return typeRef(f.Enum())
	}
	return f.Kind().String()
}

func defaultText(f protoreflect.FieldDescriptor) string {
	v := f.Default()
	switch f.Kind() {
	case protoreflect.StringKind:
		return strconv.Quote(v.String())
	case protoreflect.BytesKind:
		return strconv.Quote(string(v.Bytes()))
	case protoreflect.EnumKind:
		return string(f.DefaultEnumValue().Name())
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		s := strconv.FormatFloat(v.Float(), 'g', -1, 64)
		switch s {
		case "+Inf":
			return "inf"
		case "-Inf":
			return "-inf"
		case "NaN":
			return "nan"
		}
		return s
	}
	return fmt.Sprint(v.Interface())
}

func (p *printer) service(s protoreflect.ServiceDescriptor) {
	p.line("service %s {", s.Name())
	p.indent++
	for i := 0; i < s.Methods().Len(); i++ {
		m := s.Methods().Get(i)
		in, out := typeRef(m.Input()), typeRef(m.Output())
		if m.IsStreamingClient() {
			in = "stream " + in
		}
		if m.IsStreamingServer() {
			out = "stream " + out
		}
		p.line("rpc %s(%s) returns (%s);", m.Name(), in, out)
	}
	p.indent--
	p.line("}")
}

// messageCount reports the number of top-level and nested messages, for the
// summary.
func messageCount(file protoreflect.FileDescriptor) (messages, enums int) {
	var walk func(protoreflect.MessageDescriptors)
	walk = func(ms protoreflect.MessageDescriptors) {
		for i := 0; i < ms.Len(); i++ {
			m := ms.Get(i)
			if m.IsMapEntry() {
				continue
			}
			messages++
			enums += m.Enums().Len()
			walk(m.Messages())
		}
	}
	enums = file.Enums().Len()
	walk(file.Messages())
	return messages, enums
}
