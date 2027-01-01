package quadcortex

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/pb"
	"github.com/nerdwave-nick/go-quadcortex/coros4.2.0/internal/wire"
)

// maxCatalogueSize caps what ParseCatalogue decompresses. The unit's
// catalogue is about 725 KB of XML (protocol.md 7.8).
const maxCatalogueSize = 8 << 20

// Catalogue is what the unit knows about its block models (protocol.md 7.8):
// their names and their parameters' names, ranges, units and labels. It is
// immutable and safe to share between goroutines.
type Catalogue struct {
	models map[ModelID]catalogueModel
}

// catalogueModel is a model as the catalogue lists it. Clones are resolved on
// lookup, not when parsing: the order of the models doesn't matter then, and
// many clones of a large base take no more memory than the file.
type catalogueModel struct {
	info   ModelInfo // Params as listed, which for a clone is what differs
	clone  bool
	base   ModelID // of a clone; 0 if the attribute is unusable
	places []int   // of a clone: per listed parameter, what it replaces
}

// Places of a clone's parameter that don't replace one of the base.
const (
	placeAppend  = -1
	placeInvalid = -2
)

// ModelInfo describes one block model. It is the caller's own copy.
type ModelInfo struct {
	ID   ModelID
	Name string
	// BasedOn names the product the model is based on; often empty.
	BasedOn string
	// Params lists the model's parameters; the list index is the parameter
	// index. Names repeat within many models, so a name alone may not
	// identify a parameter. Blocks carry one parameter more than the
	// catalogue describes; what it is isn't known. Params is empty if the
	// model has none or the catalogue defines them in terms of a model it
	// doesn't describe properly.
	Params []ParamInfo
}

// ParamInfo describes one parameter of a model and converts between its wire
// value, 0 to 1 as in Param.Value and SetParameter, and what a user sees: a
// real value in Unit, or one of Labels.
type ParamInfo struct {
	// Index is the parameter's index in Block.Params and SetParameter.
	Index int
	Name  string
	// Type is the control the unit draws, e.g. "float", "switch" or
	// "comboBox".
	Type string
	// Unit is the unit of the real values, e.g. "dB"; may be empty.
	Unit string
	// Min and Max are the real values at the wire values 0 and 1. They
	// are 0 unless Scaled reports true.
	Min, Max float64
	// Default is the real default. It is 0 unless HasDefault is set.
	Default    float64
	HasDefault bool
	// Steps is the number of positions, or 0 if the unit doesn't tell. It
	// doesn't limit what can be set: the unit keeps values in between.
	Steps int
	// Labels are a selector's positions in order; nil for a parameter
	// that isn't one.
	Labels []string
	// MinLabel, MidLabel and MaxLabel are what the unit shows instead of
	// the number at the lower end, the middle and the upper end, such as
	// "OFF". Empty where it shows the number.
	MinLabel, MidLabel, MaxLabel string
	// Integer reports whether the unit shows the value without decimals.
	Integer bool
	// Hidden reports whether the unit doesn't show the parameter.
	Hidden bool
	// Dynamic marks a selector whose labels depend on the preset, such as
	// one that chooses a sidechain source. The unit sends the list that
	// applies with the block: see Param.Sources. If that is empty here, the
	// unit hasn't sent it. The catalogue's own list would mislead, so the
	// parameter has no Labels, Steps or Default and isn't Scaled.
	Dynamic bool

	scale scale
}

// Model returns the model with the given ID, e.g. Block.Model, or false if
// the catalogue doesn't have it.
func (c *Catalogue) Model(id ModelID) (ModelInfo, bool) {
	m, ok := c.models[id]
	if !ok {
		return ModelInfo{}, false
	}
	info := m.info
	info.Params = c.params(m)
	for i := range info.Params {
		info.Params[i].Index = i
		info.Params[i].Labels = slices.Clone(info.Params[i].Labels)
	}
	return info, true
}

// params returns a new list of m's parameters in wire order. A clone has
// those of its base, with some replaced and others appended (protocol.md
// 7.8); if its base or an index isn't usable, none are known.
func (c *Catalogue) params(m catalogueModel) []ParamInfo {
	if !m.clone {
		return slices.Clone(m.info.Params)
	}
	base, ok := c.models[m.base]
	if !ok || base.clone {
		return nil
	}
	n := len(base.info.Params)
	out := slices.Clone(base.info.Params)
	for i, p := range m.info.Params {
		switch at := m.places[i]; {
		case at == placeAppend:
			out = append(out, p)
		case at >= 0 && at < n:
			out[at] = p
		default:
			return nil
		}
	}
	return out
}

// Scaled reports whether the parameter's scale is known, so that Encode and
// Decode work. It isn't where the catalogue gives no range or names a
// constant whose value isn't known, or if the parameter is Dynamic; such a
// parameter has only its wire value.
func (p ParamInfo) Scaled() bool { return p.scale.known }

// Interpolated reports whether the scale is a curve given as points, between
// which Encode and Decode interpolate linearly. That reading is unconfirmed:
// no value seen from a unit proves it (protocol.md 7.8).
func (p ParamInfo) Interpolated() bool { return p.scale.xs != nil }

// Settable reports whether the parameter is a value to set. Texts, meters
// and placeholders aren't.
func (p ParamInfo) Settable() bool {
	return hasValue(p.Type) && !strings.HasSuffix(strings.ToLower(p.Type), "meter")
}

// hasValue reports whether a parameter of type typ holds a number.
func hasValue(typ string) bool { return typ != "" && typ != "string" && typ != "empty" }

// Encode returns the wire value for a real value, for SetParameter. Min and
// Max give exactly 0 and 1. Values travel as float32, and the result is
// already rounded to one, so it compares equal to the Param.Value the unit
// reports after the write.
//
// It fails with ErrInvalid if real lies outside Min to Max, or if the
// parameter isn't Scaled and Settable.
func (p ParamInfo) Encode(real float64) (float64, error) {
	switch {
	case !p.Settable():
		return 0, invalidf("%v is not a value to set", p)
	case !p.Scaled():
		return 0, invalidf("%v has no known scale", p)
	case !(real >= p.scale.min && real <= p.scale.max): // also NaN
		return 0, invalidf("%v: %v is outside %v to %v %s", p, real, p.scale.min, p.scale.max, p.Unit)
	}
	return float64(float32(p.scale.encode(real))), nil
}

// Decode returns the real value for a wire value. It returns false if the
// parameter isn't Scaled or v isn't in 0 to 1. 0 and 1 give exactly Min and
// Max. Elsewhere the result carries the rounding of the wire's float32, so
// round it for display.
func (p ParamInfo) Decode(v float64) (float64, bool) {
	if !p.Scaled() || !(v >= 0 && v <= 1) {
		return 0, false
	}
	return p.scale.decode(v), true
}

// EncodeLabel returns the wire value of a selector's position, for
// SetParameter. If the label repeats, it is the first one. It fails with
// ErrInvalid if the parameter has no such label or isn't Settable.
func (p ParamInfo) EncodeLabel(label string) (float64, error) {
	if !p.Settable() {
		return 0, invalidf("%v is not a value to set", p)
	}
	k := slices.Index(p.Labels, label)
	if k < 0 {
		return 0, invalidf("%v has no label %q", p, label)
	}
	if k == 0 {
		return 0, nil // also for a single label
	}
	return float64(float32(float64(k) / float64(len(p.Labels)-1))), nil
}

// LabelAt returns the label of the position nearest to a wire value. It
// returns false if the parameter has no labels or v isn't in 0 to 1.
func (p ParamInfo) LabelAt(v float64) (string, bool) {
	if len(p.Labels) == 0 || !(v >= 0 && v <= 1) {
		return "", false
	}
	return p.Labels[int(math.Round(v*float64(len(p.Labels)-1)))], true
}

// String returns e.g. `parameter 2 "GAIN"`.
func (p ParamInfo) String() string { return fmt.Sprintf("parameter %d %q", p.Index, p.Name) }

// scale maps wire values 0..1 to min..max (protocol.md 7.8): with a skew, or
// along the points xs, ys when those are set.
type scale struct {
	known    bool
	min, max float64
	skew     float64
	xs, ys   []float64
}

func (s *scale) encode(real float64) float64 {
	if s.xs != nil {
		return interpolate(s.ys, s.xs, real)
	}
	return math.Pow((real-s.min)/(s.max-s.min), s.skew)
}

func (s *scale) decode(v float64) float64 {
	if v == 1 {
		return s.max // min + (max - min) may round to something else
	}
	if s.xs != nil {
		return interpolate(s.xs, s.ys, v)
	}
	return clamp(s.min+(s.max-s.min)*math.Pow(v, 1/s.skew), s.min, s.max)
}

// interpolate maps x, which lies within from, to the matching place in to.
// Both lists are strictly increasing and equally long.
func interpolate(from, to []float64, x float64) float64 {
	i, exact := slices.BinarySearch(from, x)
	if exact {
		return to[i]
	}
	lo, hi := to[i-1], to[i]
	return clamp(lo+(hi-lo)*((x-from[i-1])/(from[i]-from[i-1])), lo, hi)
}

func clamp(x, lo, hi float64) float64 { return min(max(x, lo), hi) }

// constants are the named constants whose values follow from evidence
// (protocol.md 7.8). Any other name is unknown, and never guessed.
var constants = map[string]float64{
	"MIN_EQ_DB":              -12,
	"MAX_EQ_DB":              12,
	"MIN_MIXER_DB":           -40,
	"MAX_MIXER_DB":           12,
	"MIN_CABSIM_DB":          -40,
	"MAX_CABSIM_DB":          6,
	"MIN_FXLOOP_OUT_GAIN_DB": -40,
	"MAX_FXLOOP_OUT_GAIN_DB": 0,
	"MIN_FXLOOP_IN_GAIN_DB":  -40,
	"MAX_FXLOOP_IN_GAIN_DB":  12,
	"MIN_TEMPO":              40,
	"MAX_TEMPO":              240,
	"MIN_EQ_FREQ":            20,
	"MAX_EQ_FREQ":            20000,
}

// number parses a finite number.
func number(s string) (float64, bool) {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
}

// realValue parses a number or the name of a known constant.
func realValue(s string) (float64, bool) {
	if f, ok := constants[strings.TrimSpace(s)]; ok {
		return f, true
	}
	return number(s)
}

// numbers parses a list separated by commas or spaces.
func numbers(s string) ([]float64, bool) {
	fields := strings.Fields(strings.ReplaceAll(s, ",", " "))
	out := make([]float64, len(fields))
	for i, f := range fields {
		var ok bool
		if out[i], ok = number(f); !ok {
			return nil, false
		}
	}
	return out, true
}

// span reports whether lo to hi is a usable range.
func span(lo, hi float64) bool { return lo < hi && !math.IsInf(hi-lo, 0) }

// skewScale returns the scale for the min, max and skew attributes, not
// known if any of them isn't usable.
func skewScale(minimum, maximum, skew string) scale {
	var s scale
	var okMin, okMax bool
	switch sk := strings.TrimSpace(skew); sk {
	case "", "LIN_SKEW":
		s.skew = 1
	case "LOG_SKEW":
		s.skew = 0.3
	default:
		var ok bool
		if s.skew, ok = number(sk); !ok || s.skew <= 0 {
			return scale{}
		}
	}
	s.min, okMin = realValue(minimum)
	s.max, okMax = realValue(maximum)
	if !okMin || !okMax || !span(s.min, s.max) {
		return scale{}
	}
	s.known = true
	return s
}

// curveScale returns the scale for the xValues and yValues attributes. It is
// known only if the points cover the wire range 0 to 1 and rise all the way,
// so that they can be read in both directions without guessing.
func curveScale(xValues, yValues string) scale {
	xs, okX := numbers(xValues)
	ys, okY := numbers(yValues)
	n := len(xs)
	if !okX || !okY || n < 2 || len(ys) != n || xs[0] != 0 || xs[n-1] != 1 || !span(ys[0], ys[n-1]) {
		return scale{}
	}
	for i := 1; i < n; i++ {
		if xs[i] <= xs[i-1] || ys[i] <= ys[i-1] {
			return scale{}
		}
	}
	return scale{known: true, min: ys[0], max: ys[n-1], xs: xs, ys: ys}
}

// ParseCatalogue parses a model_repo_payload, the unit's answer to a
// ModelRepo READ. Most callers use Device.Catalogue instead.
//
// A payload that isn't a catalogue fails with ErrCatalogue. Details the
// parser can't use don't: a parameter with an odd range is not Scaled, one
// with an odd list of labels has none, a clone of an unusable model has no
// parameters, and a model without a usable ID is left out.
func ParseCatalogue(payload []byte) (*Catalogue, error) {
	doc, err := unpackCatalogue(payload)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCatalogue, err)
	}
	c := &Catalogue{models: map[ModelID]catalogueModel{}}
	if err := c.parse(xml.NewDecoder(bytes.NewReader(doc))); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrCatalogue, err)
	}
	if len(c.models) == 0 {
		return nil, fmt.Errorf("%w: no models", ErrCatalogue)
	}
	return c, nil
}

// unpackCatalogue returns ModelRepo.xml from the gzipped tar archive.
func unpackCatalogue(payload []byte) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("gzip: %w", err)
	}
	// Reading to the end before using any of it checks the checksum.
	archive, err := readCapped(zr)
	if err != nil {
		return nil, fmt.Errorf("gzip: %w", err)
	}
	tr := tar.NewReader(bytes.NewReader(archive))
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return nil, errors.New("tar: no ModelRepo.xml")
		}
		if err != nil {
			return nil, fmt.Errorf("tar: %w", err)
		}
		if h.Typeflag != tar.TypeReg || path.Base(h.Name) != "ModelRepo.xml" {
			continue
		}
		doc, err := readCapped(tr) // a sparse file may be larger than the archive
		if err != nil {
			return nil, fmt.Errorf("tar: %w", err)
		}
		return doc, nil
	}
}

func readCapped(r io.Reader) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, maxCatalogueSize+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxCatalogueSize {
		return nil, fmt.Errorf("more than %d bytes", maxCatalogueSize)
	}
	return b, nil
}

// parse reads <Models><Category><Model><Parameter>; other elements are
// ignored.
func (c *Catalogue) parse(d *xml.Decoder) error {
	for {
		t, err := d.Token()
		if errors.Is(err, io.EOF) {
			return errors.New("xml: no <Models>")
		}
		if err != nil {
			return fmt.Errorf("xml: %w", err)
		}
		if root, ok := t.(xml.StartElement); ok {
			if root.Name.Local != "Models" {
				return fmt.Errorf("xml: <%s> instead of <Models>", root.Name.Local)
			}
			break
		}
	}
	err := children(d, "Category", func(xml.StartElement) error {
		return children(d, "Model", func(e xml.StartElement) error {
			a := attributes(e)
			id := modelID(a["id"])
			m := catalogueModel{info: ModelInfo{ID: id, Name: strings.TrimSpace(a["name"]), BasedOn: strings.TrimSpace(a["tm"])}}
			if base, ok := a["clones"]; ok {
				m.clone, m.base = true, modelID(base)
			}
			if err := children(d, "Parameter", func(e xml.StartElement) error {
				a := attributes(e)
				m.info.Params = append(m.info.Params, newParamInfo(a))
				if m.clone { // elsewhere, replaces means something else
					m.places = append(m.places, place(a))
				}
				return d.Skip()
			}); err != nil {
				return err
			}
			if _, dup := c.models[id]; id != 0 && !dup {
				c.models[id] = m
			}
			return nil
		})
	})
	if err != nil {
		return fmt.Errorf("xml: %w", err)
	}
	return nil
}

// children calls f for each child called name of the element whose start tag
// was read last, up to and including its end tag. f must consume the child.
// Other children are skipped.
func children(d *xml.Decoder, name string, f func(xml.StartElement) error) error {
	for {
		t, err := d.Token()
		if err != nil {
			return err
		}
		switch t := t.(type) {
		case xml.EndElement:
			return nil
		case xml.StartElement:
			if t.Name.Local == name {
				err = f(t)
			} else {
				err = d.Skip()
			}
			if err != nil {
				return err
			}
		}
	}
}

func attributes(e xml.StartElement) map[string]string {
	a := make(map[string]string, len(e.Attr))
	for _, at := range e.Attr {
		if at.Name.Space == "" {
			a[at.Name.Local] = at.Value
		}
	}
	return a
}

// modelID parses a model ID; 0 if it isn't one.
func modelID(s string) ModelID {
	id, err := strconv.ParseUint(strings.TrimSpace(s), 10, 32)
	if err != nil {
		return 0
	}
	return ModelID(id)
}

// place returns where a clone's parameter goes.
func place(a map[string]string) int {
	s, ok := a["replaces"]
	if !ok {
		return placeAppend
	}
	i, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || i < 0 {
		return placeInvalid
	}
	return i
}

// newParamInfo returns the parameter described by an element's attributes,
// without its index.
func newParamInfo(a map[string]string) ParamInfo {
	text := func(name string) string { return strings.TrimSpace(a[name]) }
	isTrue := func(name string) bool { return strings.EqualFold(text(name), "true") }
	p := ParamInfo{
		Name:     text("name"),
		Type:     text("type"),
		Unit:     text("units"),
		MinLabel: text("min_string"),
		MidLabel: text("mid_string"),
		MaxLabel: text("max_string"),
		Integer:  isTrue("showAsInteger"),
		Hidden:   isTrue("hidden"),
		Dynamic:  isTrue("dynamic"),
	}
	if p.Dynamic || !hasValue(p.Type) {
		return p
	}

	if n, err := strconv.Atoi(text("steps")); err == nil && n > 0 {
		p.Steps = n
	}
	if names := text("stepNames"); names != "" && strings.Count(names, ",")+1 == p.Steps {
		p.Labels = strings.Split(names, ",")
		for i, l := range p.Labels {
			p.Labels[i] = strings.TrimSpace(l)
		}
	}

	if text("xValues") != "" || text("yValues") != "" {
		// A curve that can't be used leaves the scale unknown; min, max
		// and skew don't stand in for it. The default is a wire value.
		p.scale = curveScale(a["xValues"], a["yValues"])
		if v, ok := number(a["defaultValue"]); ok {
			p.Default, p.HasDefault = p.Decode(v)
		}
	} else {
		p.scale = skewScale(a["min"], a["max"], a["skew"])
		if v, ok := realValue(a["defaultValue"]); ok {
			p.Default, p.HasDefault = v, true
		}
	}
	p.Min, p.Max = p.scale.min, p.scale.max
	return p
}

// Catalogue returns the unit's model catalogue. The default connect sequence
// has read it already; after the others, the first call reads it from the
// unit, which takes about a second, and ctx bounds that read. It is parsed
// on first use and kept, so later calls are cheap and keep working after the
// session ends.
//
// It fails with ErrCatalogue if the unit's catalogue can't be parsed. The
// session isn't affected by that.
func (d *Device) Catalogue(ctx context.Context) (*Catalogue, error) {
	parse := d.keptCatalogue()
	if parse == nil {
		var err error
		if parse, err = d.readCatalogue(ctx); err != nil {
			return nil, &OpError{Op: "Catalogue", Err: err}
		}
	}
	c, err := parse()
	if err != nil {
		return nil, &OpError{Op: "Catalogue", Err: err}
	}
	return c, nil
}

// readCatalogue reads the catalogue from the unit, unless another call did so
// while this one waited its turn.
func (d *Device) readCatalogue(ctx context.Context) (func() (*Catalogue, error), error) {
	if err := d.lockOp(ctx); err != nil {
		return nil, err
	}
	defer d.unlockOp()
	if parse := d.keptCatalogue(); parse != nil {
		return parse, nil
	}
	in, err := d.readOne(ctx, wire.TypeModelRepo, d.cfg.timing.connectReply)
	if err != nil {
		return nil, fmt.Errorf("read %v: %w", wire.TypeModelRepo, err)
	}
	d.keepCatalogue(in)
	if parse := d.keptCatalogue(); parse != nil {
		return parse, nil
	}
	return nil, fmt.Errorf("%w: the unit sent none", ErrCatalogue)
}

// keepCatalogue keeps the payload of a ModelRepo reply, if it has one, to be
// parsed on first use.
func (d *Device) keepCatalogue(in *inbound) {
	m, _ := in.msg.(*pb.ModelRepoMessage)
	payload := m.GetModelRepoPayload()
	if len(payload) == 0 {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.catalogue = sync.OnceValues(func() (*Catalogue, error) { return ParseCatalogue(payload) })
}

func (d *Device) keptCatalogue() func() (*Catalogue, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.catalogue
}
