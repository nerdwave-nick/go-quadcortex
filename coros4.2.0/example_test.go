package quadcortex_test

import (
	"context"
	"errors"
	"fmt"
	"log"

	quadcortex "github.com/nerdwave-nick/go-quadcortex/coros4.2.0"
	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/fakeqc"
)

// The examples run against an in-memory unit. With hardware, open the
// transport with the hidraw package instead:
//
//	t, err := hidraw.Open()
var openUnit = func() (quadcortex.Transport, *fakeqc.Unit) {
	u := fakeqc.New(fakeqc.Options{})
	return u, u
}

func Example() {
	t, _ := openUnit() // t, err := hidraw.Open()
	ctx := context.Background()

	dev, err := quadcortex.Connect(ctx, t)
	if err != nil {
		log.Fatal(err)
	}
	defer dev.Close()

	id := dev.Identity()
	fmt.Printf("%s, CorOS %s (supported: %v)\n", id.Name, id.Release, id.Supported())

	st := dev.State()
	fmt.Printf("preset %v %q, scene %v, unsaved changes: %v\n", st.Preset, st.PresetName, st.Scene, st.Dirty)
	// Output:
	// Fake Cortex, CorOS 4.2.0 (supported: true)
	// preset "/media/p4/Presets/Test Setlist" #0 "Clean", scene A, unsaved changes: false
}

func ExampleDevice_State() {
	t, _ := openUnit()
	dev, err := quadcortex.Connect(context.Background(), t)
	if err != nil {
		log.Fatal(err)
	}
	defer dev.Close()

	st := dev.State()
	for _, b := range st.Blocks() {
		fmt.Printf("%v: model %d, bypassed: %v, %d parameters\n", b.Cell, b.Model, b.Bypassed, len(b.Params))
	}
	fmt.Println("2B output muted:", st.OutputMuted(quadcortex.Row2B))
	fmt.Println("2A noise gate:", st.NoiseGate(quadcortex.Row2A))
	// Output:
	// 1A/1: model 4000, bypassed: false, 5 parameters
	// 1A/4: model 16005, bypassed: false, 5 parameters
	// 1A/5: model 2000, bypassed: false, 5 parameters
	// 1B/3: model 18, bypassed: false, 5 parameters
	// 2B/8: model 7000, bypassed: false, 5 parameters
	// 2B output muted: false
	// 2A noise gate: true
}

func ExampleDevice_Subscribe() {
	t, unit := openUnit()
	dev, err := quadcortex.Connect(context.Background(), t)
	if err != nil {
		log.Fatal(err)
	}
	events, stop := dev.Subscribe()
	defer stop()

	unit.UnitSelectScene(2) // someone presses a scene footswitch
	unit.UnitSetBypass(3, 7, true)
	dev.Close()

	for ev := range events {
		switch ev := ev.(type) {
		case quadcortex.SceneChanged:
			fmt.Printf("scene %v (by %v)\n", ev.Scene, ev.Origin)
		case quadcortex.BlockChanged:
			fmt.Printf("block %v bypassed: %v (by %v)\n", ev.Cell, ev.Block.Bypassed, ev.Origin)
		case quadcortex.Disconnected:
			fmt.Println("disconnected; closed by us:", errors.Is(ev.Err, quadcortex.ErrClosed))
		}
	}
	// Output:
	// scene C (by unit)
	// block 2B/8 bypassed: true (by unit)
	// disconnected; closed by us: true
}

func ExampleDevice_SetBypass() {
	t, _ := openUnit()
	ctx := context.Background()
	dev, err := quadcortex.Connect(ctx, t)
	if err != nil {
		log.Fatal(err)
	}
	defer dev.Close()

	cell, err := quadcortex.ParseCell("2B/8")
	if err != nil {
		log.Fatal(err)
	}
	switch err := dev.SetBypass(ctx, cell, true); {
	case errors.Is(err, quadcortex.ErrUnconfirmedWrite):
		log.Fatal("the write may or may not have reached the unit; read the state before retrying")
	case err != nil:
		log.Fatal(err)
	}
	b, _ := dev.State().Block(cell)
	fmt.Printf("%v bypassed: %v\n", cell, b.Bypassed)
	// Output:
	// 2B/8 bypassed: true
}

func ExampleDevice_Catalogue() {
	t, _ := openUnit()
	ctx := context.Background()
	dev, err := quadcortex.Connect(ctx, t)
	if err != nil {
		log.Fatal(err)
	}
	defer dev.Close()

	cat, err := dev.Catalogue(ctx)
	if err != nil {
		log.Fatal(err)
	}
	cell := quadcortex.Cell{Row: quadcortex.Row2B, Column: 7}
	block, _ := dev.State().Block(cell)
	model, ok := cat.Model(block.Model)
	if !ok {
		log.Fatal("the unit doesn't describe this model")
	}

	threshold := model.Params[0]
	fmt.Printf("%s %s: %v to %v %s\n", model.Name, threshold.Name, threshold.Min, threshold.Max, threshold.Unit)
	v, err := threshold.Encode(-63) // -63 dB
	if err != nil {
		log.Fatal(err)
	}
	if err := dev.SetParameter(ctx, cell, threshold.Index, v); err != nil {
		log.Fatal(err)
	}

	mode := model.Params[1]
	if v, err = mode.EncodeLabel("Hard"); err != nil {
		log.Fatal(err)
	}
	if err := dev.SetParameter(ctx, cell, mode.Index, v); err != nil {
		log.Fatal(err)
	}

	block, _ = dev.State().Block(cell)
	wire := block.Params[threshold.Index].Value
	if db, ok := threshold.Decode(wire); ok {
		fmt.Printf("%.4f on the wire is %.1f %s\n", wire, db, threshold.Unit)
	}
	label, _ := mode.LabelAt(block.Params[mode.Index].Value)
	fmt.Println(mode.Name, label)
	// Output:
	// Test Gate THRESHOLD: -90 to 0 dB
	// 0.4856 on the wire is -63.0 dB
	// MODE Hard
}

// Choosing the sidechain source of a block: what there is to choose depends on
// the preset, so the list comes from the state.
func ExampleParam_EncodeSource() {
	t, _ := openUnit()
	ctx := context.Background()
	dev, err := quadcortex.Connect(ctx, t)
	if err != nil {
		log.Fatal(err)
	}
	defer dev.Close()
	cell := quadcortex.Cell{Row: quadcortex.Row2A, Column: 0}
	if err := dev.AddBlock(ctx, cell, fakeqc.SidechainHash); err != nil {
		log.Fatal(err)
	}

	block, _ := dev.State().Block(cell)
	param := block.Params[fakeqc.SidechainParam]
	for k, s := range param.Sources {
		if !s.IsBlock || s.Cell != (quadcortex.Cell{Row: quadcortex.Row2B, Column: 7}) {
			continue
		}
		v, err := param.EncodeSource(k)
		if err != nil {
			log.Fatal(err)
		}
		if err := dev.SetParameter(ctx, cell, param.Index, v); err != nil {
			log.Fatal(err)
		}
	}

	block, _ = dev.State().Block(cell)
	param = block.Params[fakeqc.SidechainParam]
	if k, ok := param.Source(); ok {
		fmt.Printf("%q at %v is source %d of %d\n", param.Sources[k].Name, param.Sources[k].Cell, k+1, len(param.Sources))
	}
	// Output:
	// "Block 7000" at 2B/8 is source 8 of 8
}
