package quadcortex

import "sync"

// Event is a change reported by a Device: one of SceneChanged,
// PresetChanged, BlockChanged, RowChanged, DirtyChanged or Disconnected.
// Events come from the device's pushes and from the replies to this client's
// own requests; the state has been updated by the time an event is delivered.
type Event interface {
	isEvent()
}

// SceneChanged reports a new active scene.
type SceneChanged struct {
	Scene  Scene
	Origin Origin
}

// PresetChanged reports that a preset was loaded, or that the loaded preset's
// place changed. The whole grid may differ afterwards; BlockChanged and
// RowChanged events for the differences are delivered before it.
type PresetChanged struct {
	Preset PresetRef
	// Name is the live preset's name.
	Name   string
	Origin Origin
}

// BlockChanged reports a change to a block's stored settings: added,
// removed, a different model, bypass or parameters, or what a parameter offers
// (Param.Sources), which changes when other blocks come and go. A scene switch changes
// which per-scene values are active without a BlockChanged.
type BlockChanged struct {
	Cell Cell
	// Block is the block as it is now. It is the zero Block when Empty.
	Block Block
	// Empty is true when the slot is now empty.
	Empty  bool
	Origin Origin
}

// RowChanged reports that a row's output mute or input noise gate changed,
// as seen in the active scene.
type RowChanged struct {
	Row         Row
	OutputMuted bool
	NoiseGate   bool
	Origin      Origin
}

// DirtyChanged reports that the live preset now has, or no longer has,
// unsaved changes. The device never attributes this to a request, so it has
// no Origin.
type DirtyChanged struct {
	Dirty bool
}

// Disconnected is the last event of a session. Err is ErrClosed after Close,
// otherwise an error wrapping ErrDisconnected with the cause.
type Disconnected struct {
	Err error
}

func (SceneChanged) isEvent()  {}
func (PresetChanged) isEvent() {}
func (BlockChanged) isEvent()  {}
func (RowChanged) isEvent()    {}
func (DirtyChanged) isEvent()  {}
func (Disconnected) isEvent()  {}

// subscriber queues events without limit, so a slow consumer never stalls
// the device's reader, and hands them out in order on its channel.
type subscriber struct {
	out    chan Event
	wake   chan struct{}
	stop   chan struct{}
	once   sync.Once
	mu     sync.Mutex
	queue  []Event
	ending bool // the final event is queued
}

func newSubscriber() *subscriber {
	s := &subscriber{
		out:  make(chan Event, 16),
		wake: make(chan struct{}, 1),
		stop: make(chan struct{}),
	}
	go s.run()
	return s
}

// push queues ev. final marks the last event; the channel closes after it.
func (s *subscriber) push(ev Event, final bool) {
	s.mu.Lock()
	if s.ending {
		s.mu.Unlock()
		return
	}
	s.queue = append(s.queue, ev)
	s.ending = final
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *subscriber) cancel() { s.once.Do(func() { close(s.stop) }) }

func (s *subscriber) run() {
	defer close(s.out)
	for {
		s.mu.Lock()
		batch, ending := s.queue, s.ending
		s.queue = nil
		s.mu.Unlock()
		for _, ev := range batch {
			select {
			case s.out <- ev:
			case <-s.stop:
				return
			}
		}
		if ending {
			// Nothing is queued after the final event, so the batch held it.
			return
		}
		select {
		case <-s.wake:
		case <-s.stop:
			return
		}
	}
}
