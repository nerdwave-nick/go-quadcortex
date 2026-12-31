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
