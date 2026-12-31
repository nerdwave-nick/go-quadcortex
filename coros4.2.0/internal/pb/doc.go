// Package pb holds the Go code generated from the CorOS 4.2.0 message schemas
// in ../../schema/descriptors.binpb. The schemas were recovered from Cortex
// Control 4.2.0; nothing here is written by hand except this file.
//
// The types never appear in the public API of the module.
package pb

//go:generate protoc --proto_path=../../schema --descriptor_set_in=../../schema/descriptors.binpb --go_out=. --go_opt=paths=source_relative --go_opt=MPreset.proto=github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/pb --go_opt=MProductionAutomation.proto=github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/pb Preset.proto ProductionAutomation.proto
